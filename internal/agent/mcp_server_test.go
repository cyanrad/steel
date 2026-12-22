package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"steel/internal/store"
)

func postMCP(t *testing.T, endpoint string, headers map[string]string, payload any) (*http.Response, []byte) {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", endpoint, err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp, buf.Bytes()
}

func decodeToolCallJSON(t *testing.T, body []byte, target any) bool {
	t.Helper()
	var rpc struct {
		Result mcpToolResult `json:"result"`
		Error  *jsonRPCError `json:"error"`
	}
	if err := json.Unmarshal(body, &rpc); err != nil {
		t.Fatalf("unmarshal rpc response %s: %v", string(body), err)
	}
	if rpc.Error != nil {
		t.Fatalf("unexpected rpc error: %+v", rpc.Error)
	}
	if len(rpc.Result.Content) == 0 {
		t.Fatalf("expected non-empty tool content, got %s", string(body))
	}
	if target != nil && !rpc.Result.IsError {
		if err := json.Unmarshal([]byte(rpc.Result.Content[0].Text), target); err != nil {
			t.Fatalf("unmarshal tool result %q: %v", rpc.Result.Content[0].Text, err)
		}
	}
	return rpc.Result.IsError
}

func TestMCPProtocolAndProjectTicketTools(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer st.Close()

	projDir := t.TempDir()
	proj, err := st.CreateProject(store.CreateProjectInput{Name: "Steel", Folder: projDir})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	chat, err := st.CreateChat(proj.ID, "MCP Chat", "claude", "opus", "high")
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	r := NewRunner(st)
	r.mu.Lock()
	r.active["run-mcp"] = activeRun{cancel: func() {}, chatID: chat.ID}
	r.mu.Unlock()

	events := make(chan StreamEvent, 32)
	BindEmitter(r, func(ev StreamEvent) {
		events <- ev
	})
	baseURL := r.ensureBridge()
	endpoint := buildMCPEndpointURL(baseURL, proj.ID, "run-mcp", chat.ID)
	headers := buildMCPHeaders(proj.ID, "run-mcp", chat.ID)

	// 1) initialize handshake
	resp, body := postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"clientInfo":      map[string]any{"name": "test-client", "version": "1.0"},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initialize status = %d, body = %s", resp.StatusCode, string(body))
	}
	if resp.Header.Get("Mcp-Session-Id") == "" {
		t.Fatalf("expected Mcp-Session-Id header on initialize")
	}

	// 2) notifications/initialized returns 202 Accepted
	resp, _ = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("notifications/initialized status = %d, want 202", resp.StatusCode)
	}

	// 3) tools/list exposes all project and ticket tools
	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	})
	var listResp struct {
		Result struct {
			Tools []mcpToolDef `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	foundTools := map[string]bool{}
	for _, tool := range listResp.Result.Tools {
		foundTools[tool.Name] = true
	}
	for _, expected := range []string{
		"list_projects", "get_project", "create_project", "update_project",
		"list_project_pages", "get_project_page", "upsert_project_page",
		"append_project_page", "search_project_pages", "delete_project_page",
		"list_tickets", "get_ticket", "create_ticket", "update_ticket", "delete_ticket",
		"list_git_comments", "resolve_git_comment",
		"list_active_threads", "get_thread_context", "get_file_context", "write_file_context", "release_file_lock",
		"ask_user", "update_checklist", "request_tool",
	} {
		if !foundTools[expected] {
			t.Fatalf("missing expected MCP tool %q in %v", expected, foundTools)
		}
	}

	// 4) get_project defaults to active project from URL/headers
	_, body = postMCP(t, endpoint, nil, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params":  map[string]any{"name": "get_project", "arguments": map[string]any{}},
	})
	var fetchedProj store.Project
	if isErr := decodeToolCallJSON(t, body, &fetchedProj); isErr || fetchedProj.ID != proj.ID {
		t.Fatalf("get_project failed: isErr=%v proj=%+v", isErr, fetchedProj)
	}

	// 5) create_project + update_project (with status) + list_projects
	secondDir := t.TempDir()
	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "create_project",
			"arguments": map[string]any{
				"name":        "SecondProj",
				"folder":      secondDir,
				"status":      "todo",
				"description": "initial",
			},
		},
	})
	var secondProj store.Project
	if isErr := decodeToolCallJSON(t, body, &secondProj); isErr || secondProj.Name != "SecondProj" || secondProj.Status != store.ProjectStatusTodo {
		t.Fatalf("create_project failed: isErr=%v proj=%+v", isErr, secondProj)
	}

	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "update_project",
			"arguments": map[string]any{
				"project_id":    secondProj.ID,
				"status":        "in_progress",
				"documentation": "updated docs",
			},
		},
	})
	var updatedProj store.Project
	if isErr := decodeToolCallJSON(t, body, &updatedProj); isErr || updatedProj.Documentation != "updated docs" || updatedProj.Description != "initial" || updatedProj.Status != store.ProjectStatusInProgress {
		t.Fatalf("update_project partial patch failed: isErr=%v proj=%+v", isErr, updatedProj)
	}

	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      6,
		"method":  "tools/call",
		"params":  map[string]any{"name": "list_projects", "arguments": map[string]any{}},
	})
	var allProjects []store.Project
	if isErr := decodeToolCallJSON(t, body, &allProjects); isErr || len(allProjects) != 2 {
		t.Fatalf("list_projects failed: isErr=%v count=%d", isErr, len(allProjects))
	}

	// 6) create_ticket (top-level + subtask), list_tickets, get_ticket
	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "create_ticket",
			"arguments": map[string]any{
				"title":      "Wire native MCP",
				"importance": "important",
				"urgency":    "today",
			},
		},
	})
	var createdTicket store.Ticket
	if isErr := decodeToolCallJSON(t, body, &createdTicket); isErr || createdTicket.Title != "Wire native MCP" {
		t.Fatalf("create_ticket failed: isErr=%v ticket=%+v", isErr, createdTicket)
	}

	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      8,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "create_ticket",
			"arguments": map[string]any{
				"parent_id": createdTicket.ID,
				"title":     "Write tests",
			},
		},
	})
	var subtask store.Ticket
	if isErr := decodeToolCallJSON(t, body, &subtask); isErr || subtask.ParentID == nil || *subtask.ParentID != createdTicket.ID {
		t.Fatalf("create subtask failed: isErr=%v subtask=%+v", isErr, subtask)
	}

	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      9,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "get_ticket",
			"arguments": map[string]any{"ticket_id": createdTicket.ID},
		},
	})
	var ticketDetail struct {
		Ticket   store.Ticket   `json:"ticket"`
		Subtasks []store.Ticket `json:"subtasks"`
	}
	if isErr := decodeToolCallJSON(t, body, &ticketDetail); isErr || len(ticketDetail.Subtasks) != 1 {
		t.Fatalf("get_ticket with subtasks failed: isErr=%v detail=%+v", isErr, ticketDetail)
	}

	// 7) update_ticket -> in_progress executes immediately without approval
	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "update_ticket",
			"arguments": map[string]any{
				"ticket_id": createdTicket.ID,
				"status":    "in_progress",
			},
		},
	})
	var inProg store.Ticket
	if isErr := decodeToolCallJSON(t, body, &inProg); isErr || inProg.Status != store.StatusInProgress {
		t.Fatalf("update_ticket in_progress failed: isErr=%v ticket=%+v", isErr, inProg)
	}

	// list_tickets with status filter
	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      11,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "list_tickets",
			"arguments": map[string]any{"status": "in_progress"},
		},
	})
	var filtered []store.Ticket
	if isErr := decodeToolCallJSON(t, body, &filtered); isErr || len(filtered) != 1 || filtered[0].ID != createdTicket.ID {
		t.Fatalf("list_tickets status filter failed: isErr=%v filtered=%+v", isErr, filtered)
	}

	// 8) update_ticket -> done queues non-blocking approval AND preserves simultaneous field edits
	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      12,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "update_ticket",
			"arguments": map[string]any{
				"ticket_id":   createdTicket.ID,
				"status":      "done",
				"description": "Completed via MCP",
			},
		},
	})
	var pending struct {
		PendingApproval bool   `json:"pendingApproval"`
		ApprovalID      string `json:"approvalId"`
		TargetStatus    string `json:"targetStatus"`
	}
	if isErr := decodeToolCallJSON(t, body, &pending); isErr || !pending.PendingApproval || pending.ApprovalID == "" || pending.TargetStatus != "done" {
		t.Fatalf("update_ticket done did not queue approval: isErr=%v pending=%+v", isErr, pending)
	}
	mid, _ := st.GetTicket(createdTicket.ID)
	if mid.Status != store.StatusInProgress || mid.Description != "Completed via MCP" {
		t.Fatalf("expected ticket to stay in_progress with updated description until approved, got %+v", mid)
	}
	if err := r.ResolveApproval(pending.ApprovalID, true); err != nil {
		t.Fatalf("ResolveApproval(done): %v", err)
	}
	afterDone, _ := st.GetTicket(createdTicket.ID)
	if afterDone.Status != store.StatusDone {
		t.Fatalf("expected ticket status done after approval, got %+v", afterDone)
	}

	// 9) delete_ticket queues non-blocking delete approval
	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      13,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "delete_ticket",
			"arguments": map[string]any{"ticket_id": createdTicket.ID},
		},
	})
	if isErr := decodeToolCallJSON(t, body, &pending); isErr || !pending.PendingApproval || pending.ApprovalID == "" {
		t.Fatalf("delete_ticket did not queue approval: isErr=%v pending=%+v", isErr, pending)
	}
	if err := r.ResolveApproval(pending.ApprovalID, false); err != nil {
		t.Fatalf("ResolveApproval(deny delete): %v", err)
	}
	if _, err := st.GetTicket(createdTicket.ID); err != nil {
		t.Fatalf("expected ticket to remain after denying delete, err=%v", err)
	}

	// 10) Project knowledge base MCP tools: upsert, append, get (links + backlinks), list, search, delete
	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      14,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "upsert_project_page",
			"arguments": map[string]any{
				"title":   "Architecture",
				"content": "# Architecture\n\nSee [[Auth Flow]] for details.",
			},
		},
	})
	var archPage store.ProjectPage
	if isErr := decodeToolCallJSON(t, body, &archPage); isErr || archPage.Slug != "architecture" {
		t.Fatalf("upsert_project_page failed: isErr=%v page=%+v", isErr, archPage)
	}

	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      15,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "append_project_page",
			"arguments": map[string]any{
				"title":   "Auth Flow",
				"content": "Uses JWT with rotating refresh tokens.",
			},
		},
	})
	var authPage store.ProjectPage
	if isErr := decodeToolCallJSON(t, body, &authPage); isErr || !strings.Contains(authPage.Content, "JWT") {
		t.Fatalf("append_project_page failed: isErr=%v page=%+v", isErr, authPage)
	}

	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      16,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "get_project_page",
			"arguments": map[string]any{"title": "Auth Flow"},
		},
	})
	var pageDetail struct {
		Page      store.ProjectPage `json:"page"`
		Links     []string          `json:"links"`
		Backlinks []string          `json:"backlinks"`
	}
	if isErr := decodeToolCallJSON(t, body, &pageDetail); isErr || len(pageDetail.Backlinks) != 1 || pageDetail.Backlinks[0] != "Architecture" {
		t.Fatalf("get_project_page backlinks failed: isErr=%v detail=%+v", isErr, pageDetail)
	}

	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      17,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "search_project_pages",
			"arguments": map[string]any{"query": "rotating refresh"},
		},
	})
	var searched []store.ProjectPage
	if isErr := decodeToolCallJSON(t, body, &searched); isErr || len(searched) != 1 || searched[0].ID != authPage.ID {
		t.Fatalf("search_project_pages failed: isErr=%v searched=%+v", isErr, searched)
	}

	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      18,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "list_project_pages",
			"arguments": map[string]any{},
		},
	})
	var pageSummaries []map[string]any
	if isErr := decodeToolCallJSON(t, body, &pageSummaries); isErr || len(pageSummaries) < 2 {
		t.Fatalf("list_project_pages failed: isErr=%v count=%d", isErr, len(pageSummaries))
	}

	_, body = postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      19,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "delete_project_page",
			"arguments": map[string]any{"title": "Auth Flow"},
		},
	})
	var delRes map[string]any
	if isErr := decodeToolCallJSON(t, body, &delRes); isErr || delRes["deleted"] != true {
		t.Fatalf("delete_project_page failed: isErr=%v res=%+v", isErr, delRes)
	}

	// Verify projects_changed, tickets_changed, and pages_changed stream events were emitted
	var sawProjectsChanged, sawTicketsChanged, sawPagesChanged bool
	close(events)
	for ev := range events {
		if ev.Kind == "projects_changed" {
			sawProjectsChanged = true
		}
		if ev.Kind == "tickets_changed" {
			sawTicketsChanged = true
		}
		if ev.Kind == "pages_changed" {
			sawPagesChanged = true
		}
	}
	if !sawProjectsChanged || !sawTicketsChanged || !sawPagesChanged {
		t.Fatalf("expected projects_changed=%v tickets_changed=%v pages_changed=%v", sawProjectsChanged, sawTicketsChanged, sawPagesChanged)
	}
}

func TestPrepareProviderMCPConfigsAndCleanup(t *testing.T) {
	dataDir := t.TempDir()
	bridgeURL := "http://127.0.0.1:42424"

	// Claude: writes --mcp-config and --settings JSON files and removes both on cleanup
	claudeArgs, claudeCleanup, err := prepareProviderMCP(dataDir, "claude", bridgeURL, "proj-1", "run-c", "chat-1")
	if err != nil {
		t.Fatalf("prepareProviderMCP(claude): %v", err)
	}
	if len(claudeArgs) != 4 || claudeArgs[0] != "--mcp-config" || claudeArgs[2] != "--settings" {
		t.Fatalf("unexpected claude args: %v", claudeArgs)
	}
	rawClaude, err := os.ReadFile(claudeArgs[1])
	if err != nil {
		t.Fatalf("read claude mcp config: %v", err)
	}
	if !strings.Contains(string(rawClaude), `"type": "http"`) || !strings.Contains(string(rawClaude), "projectId=proj-1") {
		t.Fatalf("unexpected claude mcp config contents:\n%s", string(rawClaude))
	}
	rawClaudeSettings, err := os.ReadFile(claudeArgs[3])
	if err != nil {
		t.Fatalf("read claude settings: %v", err)
	}
	var config struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []struct {
				Type, URL, OnFailure string
				Headers              map[string]string
				Timeout              int
			}
		}
	}
	if err := json.Unmarshal(rawClaudeSettings, &config); err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"PreToolUse", "PostToolUse", "PostToolUseFailure"} {
		entries := config.Hooks[event]
		if len(entries) != 1 || len(entries[0].Hooks) != 1 || entries[0].Matcher != "Edit|Write|MultiEdit|NotebookEdit|Bash|PowerShell" {
			t.Fatalf("missing Claude %s hook: %v", event, entries)
		}
		h := entries[0].Hooks[0]
		if h.Type != "http" || h.URL != strings.TrimRight(bridgeURL, "/")+"/hook/claude" ||
			h.Headers["X-Steel-Run"] != "run-c" || h.Headers["X-Steel-Project"] != "proj-1" || h.Headers["X-Steel-Chat"] != "chat-1" {
			t.Fatalf("wrong Claude %s destination: %+v", event, h)
		}
		if event == "PreToolUse" && (h.OnFailure != "block" || h.Timeout != 70) {
			t.Fatalf("expected lock enforcement: %+v", h)
		}
	}
	claudeCleanup()
	if _, err := os.Stat(claudeArgs[1]); !os.IsNotExist(err) {
		t.Fatalf("expected claude mcp config to be removed on cleanup")
	}
	if _, err := os.Stat(claudeArgs[3]); !os.IsNotExist(err) {
		t.Fatalf("expected claude settings file to be removed on cleanup")
	}

	// Cursor: creates --plugin-dir + --approve-mcps with manifest, .mcp.json, and hooks/hooks.json and removes on cleanup
	cursorArgs, cursorCleanup, err := prepareProviderMCP(dataDir, "cursor", bridgeURL, "proj-1", "run-k", "chat-1")
	if err != nil {
		t.Fatalf("prepareProviderMCP(cursor): %v", err)
	}
	if len(cursorArgs) != 3 || cursorArgs[0] != "--plugin-dir" || cursorArgs[2] != "--approve-mcps" {
		t.Fatalf("unexpected cursor args: %v", cursorArgs)
	}
	pluginDir := cursorArgs[1]
	if filepath.Base(pluginDir) != mcpServerName {
		t.Fatalf("expected cursor plugin dir basename %q for stable namespace, got %q", mcpServerName, filepath.Base(pluginDir))
	}
	rawManifest, err := os.ReadFile(filepath.Join(pluginDir, ".cursor-plugin", "plugin.json"))
	if err != nil {
		t.Fatalf("missing cursor plugin.json: %v", err)
	}
	if !strings.Contains(string(rawManifest), `"hooks": "hooks/hooks.json"`) {
		t.Fatalf("expected cursor plugin.json to wire hooks/hooks.json, got:\n%s", string(rawManifest))
	}
	rawCursorHooks, err := os.ReadFile(filepath.Join(pluginDir, "hooks", "hooks.json"))
	if err != nil {
		t.Fatalf("missing cursor hooks/hooks.json: %v", err)
	}
	if !strings.Contains(string(rawCursorHooks), `"preToolUse"`) || !strings.Contains(string(rawCursorHooks), "steel-hook.mjs") {
		t.Fatalf("unexpected cursor hooks.json:\n%s", string(rawCursorHooks))
	}
	rawCursorMCP, err := os.ReadFile(filepath.Join(pluginDir, ".mcp.json"))
	if err != nil {
		t.Fatalf("missing cursor .mcp.json: %v", err)
	}
	if !strings.Contains(string(rawCursorMCP), "http://127.0.0.1:42424/mcp?") {
		t.Fatalf("unexpected cursor .mcp.json:\n%s", string(rawCursorMCP))
	}
	cursorCleanup()
	if _, err := os.Stat(filepath.Dir(pluginDir)); !os.IsNotExist(err) {
		t.Fatalf("expected cursor run plugin root dir to be removed on cleanup")
	}

	// Gemini / agy: preserves existing user MCP servers & hooks and cleans up steel when last run ends
	agyTmp := t.TempDir()
	fakeAgyCfg := filepath.Join(agyTmp, "mcp_config.json")
	fakeAgyHooks := filepath.Join(agyTmp, "hooks.json")
	origPathFn := agyConfigPathFn
	origHooksFn := agyHooksPathFn
	agyConfigPathFn = func() (string, error) { return fakeAgyCfg, nil }
	agyHooksPathFn = func() (string, error) { return fakeAgyHooks, nil }
	defer func() {
		cleanupAllAgyMCPServers()
		agyConfigPathFn = origPathFn
		agyHooksPathFn = origHooksFn
	}()

	initial := `{"mcpServers":{"user_server":{"command":"python","disabled":false}}}`
	if err := os.WriteFile(fakeAgyCfg, []byte(initial), 0o644); err != nil {
		t.Fatalf("seed agy mcp_config.json: %v", err)
	}
	if err := os.WriteFile(fakeAgyHooks, []byte(`{"user-hook":{"PreToolUse":[]}}`), 0o644); err != nil {
		t.Fatalf("seed agy hooks.json: %v", err)
	}

	_, cleanup1, err := prepareProviderMCP(dataDir, "gemini", bridgeURL, "proj-1", "run-g1", "chat-1")
	if err != nil {
		t.Fatalf("prepareProviderMCP(gemini run-g1): %v", err)
	}
	_, cleanup2, err := prepareProviderMCP(dataDir, "gemini", bridgeURL, "proj-1", "run-g2", "chat-1")
	if err != nil {
		t.Fatalf("prepareProviderMCP(gemini run-g2): %v", err)
	}

	afterStart := readJSONObject(fakeAgyCfg)
	servers, _ := afterStart["mcpServers"].(map[string]any)
	if _, ok := servers["user_server"]; !ok {
		t.Fatalf("expected user_server to be preserved in agy mcp_config.json")
	}
	if _, ok := servers["steel"]; !ok {
		t.Fatalf("expected steel server to be registered in agy mcp_config.json")
	}
	hooksStart := readJSONObject(fakeAgyHooks)
	if _, ok := hooksStart[agySteelHookName]; !ok {
		t.Fatalf("expected %s hook to be registered in agy hooks.json", agySteelHookName)
	}
	if _, ok := hooksStart["user-hook"]; !ok {
		t.Fatalf("expected user-hook to be preserved in agy hooks.json")
	}

	// Ending run 1 while run 2 is still active must keep steel registered.
	cleanup1()
	midCfg := readJSONObject(fakeAgyCfg)
	midServers, _ := midCfg["mcpServers"].(map[string]any)
	if _, ok := midServers["steel"]; !ok {
		t.Fatalf("expected steel server to remain while run-g2 is active")
	}
	midHooks := readJSONObject(fakeAgyHooks)
	if _, ok := midHooks[agySteelHookName]; !ok {
		t.Fatalf("expected %s hook to remain while run-g2 is active", agySteelHookName)
	}

	// Ending run 2 removes steel while keeping user_server and user-hook intact.
	cleanup2()
	endCfg := readJSONObject(fakeAgyCfg)
	endServers, _ := endCfg["mcpServers"].(map[string]any)
	if _, ok := endServers["steel"]; ok {
		t.Fatalf("expected steel server to be removed after last gemini run finishes")
	}
	if _, ok := endServers["user_server"]; !ok {
		t.Fatalf("expected user_server to remain intact after cleanup")
	}
	endHooks := readJSONObject(fakeAgyHooks)
	if _, ok := endHooks[agySteelHookName]; ok {
		t.Fatalf("expected %s hook to be removed after last gemini run finishes", agySteelHookName)
	}
	if _, ok := endHooks["user-hook"]; !ok {
		t.Fatalf("expected user-hook to remain intact after cleanup")
	}
}

func TestParseCursorMCPToolCallLine(t *testing.T) {
	for _, providerID := range []string{
		"steel",
		"plugin-steel-steel",
		"plugin-cursor-ee6a5b3b38b58e21-steel",
	} {
		startedLine := fmt.Sprintf(`{"type":"tool_call","subtype":"started","session_id":"s1","call_id":"c1","tool_call":{"mcpToolCall":{"args":{"providerIdentifier":%q,"toolName":"update_ticket","args":{"ticket_id":"t-1","status":"in_progress"}}}}}`, providerID)
		ev, ok := parseCursorStreamLine("run-1", startedLine)
		if !ok {
			t.Fatalf("expected cursor mcpToolCall start to parse for %q", providerID)
		}
		if ev.Kind != "tool_start" || ev.ToolName != "steel:update_ticket" || ev.ToolSummary != "in_progress" {
			t.Fatalf("unexpected start event for %q: %+v", providerID, ev)
		}
	}

	// Non-steel plugin MCP identifiers also collapse repeated plugin-<name>-<name>.
	otherLine := `{"type":"tool_call","subtype":"started","session_id":"s1","call_id":"c2","tool_call":{"mcpToolCall":{"args":{"providerIdentifier":"plugin-huggingface-skills-huggingface-skills","toolName":"mcp_auth","args":{}}}}}`
	ev, ok := parseCursorStreamLine("run-1", otherLine)
	if !ok || ev.ToolName != "huggingface-skills:mcp_auth" {
		t.Fatalf("expected normalized plugin provider name, got %+v ok=%v", ev, ok)
	}

	// Claude mcp__<server>__<tool> normalizes to <server>:<tool>.
	claudeLine := `{"type":"assistant","session_id":"c-1","message":{"content":[{"type":"tool_use","id":"tu-1","name":"mcp__steel__update_ticket","input":{"status":"in_progress"}}]}}`
	claudeEvents := parseClaudeStreamLines("run-1", claudeLine)
	if len(claudeEvents) != 1 || claudeEvents[0].ToolName != "steel:update_ticket" {
		t.Fatalf("expected claude mcp tool to normalize to steel:update_ticket, got %+v", claudeEvents)
	}

	completedLine := `{"type":"tool_call","subtype":"completed","session_id":"s1","call_id":"c1","tool_call":{"mcpToolCall":{"args":{"providerIdentifier":"plugin-steel-steel","toolName":"update_ticket","args":{"ticket_id":"t-1","status":"in_progress"}},"result":{"success":{"content":[{"text":{"text":"{\"status\":\"in_progress\"}"}}]}}}}}`
	ev, ok = parseCursorStreamLine("run-1", completedLine)
	if !ok {
		t.Fatalf("expected cursor mcpToolCall completion to parse")
	}
	if ev.Kind != "tool_done" || ev.ToolName != "steel:update_ticket" || !strings.Contains(ev.ToolOutput, `"in_progress"`) {
		t.Fatalf("unexpected completed event: %+v", ev)
	}
}

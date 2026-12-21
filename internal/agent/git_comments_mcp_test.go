package agent

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"steel/internal/store"
)

func TestMCPGitCommentsToolsAndPromptContext(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "steel.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	projDir := t.TempDir()
	proj, err := st.CreateProject(store.CreateProjectInput{
		Name:   "GitCommentsProj",
		Folder: projDir,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	chat, err := st.CreateChat(proj.ID, "Handle git comments", "claude", "opus", "high")
	if err != nil {
		t.Fatalf("create chat: %v", err)
	}

	var mu sync.Mutex
	var events []StreamEvent
	runner := NewRunner(st)
	BindEmitter(runner, func(ev StreamEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	bridgeURL := runner.ensureBridge()
	endpoint := bridgeURL + "/mcp?projectId=" + proj.ID + "&runId=run-gc-1&chatId=" + chat.ID

	// Verify tools/list exposes list_git_comments and resolve_git_comment
	_, body := postMCP(t, endpoint, nil, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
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
	found := map[string]bool{}
	for _, tool := range listResp.Result.Tools {
		found[tool.Name] = true
	}
	for _, name := range []string{"list_git_comments", "resolve_git_comment"} {
		if !found[name] {
			t.Fatalf("expected MCP tool %q in tools/list", name)
		}
	}

	// Create two local git comments (one on Changes tab, one on PR #7 diff)
	c1, err := st.CreateGitComment(store.CreateGitCommentInput{
		ProjectID:   proj.ID,
		Branch:      "main",
		FilePath:    "internal/git/viewer.go",
		Side:        store.GitCommentSideNew,
		StartLine:   12,
		EndLine:     14,
		LineContent: "if err != nil {\n\treturn err\n}",
		Body:        "Wrap this error with context.",
	})
	if err != nil {
		t.Fatalf("create c1: %v", err)
	}
	c2, err := st.CreateGitComment(store.CreateGitCommentInput{
		ProjectID: proj.ID,
		Branch:    "feat/pr",
		PRNumber:  7,
		FilePath:  "frontend/src/GitView.svelte",
		Side:      store.GitCommentSideFile,
		Body:      "Avoid duplicate fetch.",
	})
	if err != nil {
		t.Fatalf("create c2: %v", err)
	}

	// Harness prompt prefix advertises open comment count and native MCP tools
	prefix := buildTicketPromptPrefix(st, proj.ID, nil, bridgeURL, "run-gc-1")
	if !strings.Contains(prefix, "Open Local Git Comments: 2") {
		t.Fatalf("expected open local git comments hint in prompt prefix, got:\n%s", prefix)
	}
	if !strings.Contains(prefix, "list_git_comments") || !strings.Contains(prefix, "resolve_git_comment") {
		t.Fatalf("expected git comment MCP tools in prompt prefix, got:\n%s", prefix)
	}

	// 1) list_git_comments defaults to open comments for active project
	_, body = postMCP(t, endpoint, nil, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "list_git_comments",
			"arguments": map[string]any{},
		},
	})
	var listed struct {
		Count    int                `json:"count"`
		Comments []store.GitComment `json:"comments"`
	}
	if isErr := decodeToolCallJSON(t, body, &listed); isErr || listed.Count != 2 {
		t.Fatalf("list_git_comments failed: isErr=%v listed=%+v", isErr, listed)
	}

	// 2) list_git_comments supports file_path and pr_number filters
	_, body = postMCP(t, endpoint, nil, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "list_git_comments",
			"arguments": map[string]any{
				"file_path": `internal\git\viewer.go`,
				"pr_number": 0,
			},
		},
	})
	if isErr := decodeToolCallJSON(t, body, &listed); isErr || listed.Count != 1 || listed.Comments[0].ID != c1.ID {
		t.Fatalf("list_git_comments filtered failed: isErr=%v listed=%+v", isErr, listed)
	}

	// 3) resolve_git_comment resolves immediately without approval and emits git_comments_changed
	_, body = postMCP(t, endpoint, nil, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "resolve_git_comment",
			"arguments": map[string]any{
				"comment_id":      c1.ID,
				"resolution_note": "Wrapped error with fmt.Errorf.",
			},
		},
	})
	var resolved store.GitComment
	if isErr := decodeToolCallJSON(t, body, &resolved); isErr {
		t.Fatalf("resolve_git_comment failed: %s", string(body))
	}
	if resolved.Status != store.GitCommentResolved || resolved.ResolvedBy != "agent" || resolved.ResolutionNote != "Wrapped error with fmt.Errorf." {
		t.Fatalf("unexpected resolved payload: %+v", resolved)
	}

	// Verify NO pending approvals were created
	approvals, err := st.ListChatPendingApprovals(chat.ID)
	if err != nil {
		t.Fatalf("ListChatPendingApprovals: %v", err)
	}
	if len(approvals) != 0 {
		t.Fatalf("expected zero approval prompts for resolve_git_comment, got %+v", approvals)
	}

	// Verify git_comments_changed event emitted
	mu.Lock()
	sawEvent := false
	for _, ev := range events {
		if ev.Kind == "git_comments_changed" && ev.ProjectID == proj.ID {
			sawEvent = true
			break
		}
	}
	mu.Unlock()
	if !sawEvent {
		t.Fatalf("expected git_comments_changed stream event, got %+v", events)
	}

	// Verify list_git_comments(open) now returns only c2
	_, body = postMCP(t, endpoint, nil, map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "list_git_comments",
			"arguments": map[string]any{"status": "open"},
		},
	})
	if isErr := decodeToolCallJSON(t, body, &listed); isErr || listed.Count != 1 || listed.Comments[0].ID != c2.ID {
		t.Fatalf("expected only c2 open after resolving c1, got %+v", listed)
	}
}

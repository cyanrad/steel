package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"steel/internal/store"
)

func TestClaudeHTTPHookCoordination(t *testing.T) {
	r := NewRunner(nil)
	folder := t.TempDir()
	r.coordinator.fileWaitTimeout = 20 * time.Millisecond
	for _, id := range []string{"A", "B"} {
		r.coordinator.RegisterRun(id, "chat"+id, "Thread "+id, "proj", folder, "claude", "Sonnet", nil)
	}
	server := httptest.NewServer(http.HandlerFunc(r.handleClaudeHook))
	defer server.Close()
	send := func(run, event, name, id string, input map[string]string) map[string]string {
		t.Helper()
		_, body := postMCP(t, server.URL, buildMCPHeaders("proj", run, "chat"+run), map[string]any{
			"hook_event_name": event, "tool_name": name, "tool_use_id": id, "tool_input": input,
		})
		var res struct {
			Output map[string]string `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal(body, &res); err != nil {
			t.Fatal(err)
		}
		return res.Output
	}
	file := map[string]string{"file_path": filepath.Join(folder, "file.py")}
	if got := send("A", "PreToolUse", "Write", "w", file); got["permissionDecision"] != "allow" {
		t.Fatalf("first write: %v", got)
	}
	send("A", "PostToolUse", "Write", "w", file)
	if got := send("B", "PreToolUse", "Edit", "edit", file); got["permissionDecision"] != "deny" || !strings.Contains(got["permissionDecisionReason"], "Thread A") {
		t.Fatalf("same-file denial: %v", got)
	}
	r.coordinator.UnregisterRun("A")
	if got := send("B", "PreToolUse", "Edit", "edit", file); got["permissionDecision"] != "allow" || got["additionalContext"] == "" {
		t.Fatalf("missing recent-edit notice: %v", got)
	}
	for _, tool := range []string{"Bash", "PowerShell"} {
		input := map[string]string{"command": "go test ./..."}
		send("B", "PreToolUse", tool, "test", input)
		send("B", "PostToolUse", tool, "other", input)
		if len(r.coordinator.shellBarriers) != 1 {
			t.Fatalf("%s barrier missing or released for wrong ID", tool)
		}
		send("B", "PostToolUseFailure", tool, "test", input)
		if len(r.coordinator.shellBarriers) != 0 {
			t.Fatalf("failed %s command retained its barrier", tool)
		}
	}
}

func TestCoordinatorHardFileLockBlocksSiblingAndReleasesOnFinish(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	projDir := t.TempDir()
	proj, err := st.CreateProject(store.CreateProjectInput{Name: "Steel", Folder: projDir})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	coord := newThreadCoordinator()
	coord.fileWaitTimeout = 120 * time.Millisecond
	coord.shellWaitTimeout = 200 * time.Millisecond

	coord.RegisterRun("run-A", "chat-A", "Thread A", proj.ID, proj.Folder, "claude", "Opus", []string{"t-1"})
	coord.RegisterRun("run-B", "chat-B", "Thread B", proj.ID, proj.Folder, "cursor", "Sonnet", []string{"t-2"})

	targetAbs := filepath.Join(proj.Folder, "internal", "agent", "agent.go")

	// 1) Run A acquires lock on agent.go cleanly.
	resA := coord.HandlePreTool(context.Background(), hookRequest{
		RunID:     "run-A",
		ChatID:    "chat-A",
		ProjectID: proj.ID,
		ToolName:  "Edit",
		ToolInput: map[string]any{"file_path": targetAbs},
	}, proj.Folder, st)
	if resA.Decision != "allow" {
		t.Fatalf("expected run-A to acquire lock, got %+v", resA)
	}

	// 2) Run A is re-entrant on the same file.
	resA2 := coord.HandlePreTool(context.Background(), hookRequest{
		RunID:     "run-A",
		ChatID:    "chat-A",
		ProjectID: proj.ID,
		ToolName:  "StrReplace",
		ToolInput: map[string]any{"path": "internal/agent/agent.go"},
	}, proj.Folder, st)
	if resA2.Decision != "allow" {
		t.Fatalf("expected re-entrant lock for run-A, got %+v", resA2)
	}

	// 3) Run B editing a DIFFERENT file succeeds immediately in parallel.
	resBOther := coord.HandlePreTool(context.Background(), hookRequest{
		RunID:     "run-B",
		ChatID:    "chat-B",
		ProjectID: proj.ID,
		ToolName:  "Write",
		ToolInput: map[string]any{"path": "frontend/src/App.svelte"},
	}, proj.Folder, st)
	if resBOther.Decision != "allow" {
		t.Fatalf("expected run-B on non-overlapping file to succeed, got %+v", resBOther)
	}

	// 4) Run B attempting to edit agent.go while Run A holds it is HARD DENIED with sibling context.
	resBConflict := coord.HandlePreTool(context.Background(), hookRequest{
		RunID:     "run-B",
		ChatID:    "chat-B",
		ProjectID: proj.ID,
		ToolName:  "StrReplace",
		ToolInput: map[string]any{"path": "internal/agent/agent.go"},
	}, proj.Folder, st)
	if resBConflict.Decision != "deny" || !strings.Contains(resBConflict.Reason, "Thread A") || !strings.Contains(resBConflict.Reason, "chat-A") {
		t.Fatalf("expected hard deny naming Thread A, got %+v", resBConflict)
	}

	// Record post-tool touch + file decision by Run A, then unregister Run A.
	coord.HandlePostTool(hookRequest{
		RunID:     "run-A",
		ChatID:    "chat-A",
		ProjectID: proj.ID,
		ToolName:  "Edit",
		ToolInput: map[string]any{"file_path": targetAbs},
	}, proj.Folder)
	_, _ = st.WriteFileContext(proj.ID, "internal/agent/agent.go", "chat-A", "Switched hook injection to per-run settings")

	// 5) Run B waits while Run A finishes in 30ms -> immediately wakes and acquires lock + gets sibling notice!
	go func() {
		time.Sleep(30 * time.Millisecond)
		coord.UnregisterRun("run-A")
	}()
	resBAfter := coord.HandlePreTool(context.Background(), hookRequest{
		RunID:     "run-B",
		ChatID:    "chat-B",
		ProjectID: proj.ID,
		ToolName:  "StrReplace",
		ToolInput: map[string]any{"path": "internal/agent/agent.go"},
	}, proj.Folder, st)
	if resBAfter.Decision != "allow" {
		t.Fatalf("expected run-B to acquire lock after run-A unregistered, got %+v", resBAfter)
	}
	if !strings.Contains(resBAfter.AdditionalContext, "Thread A") || !strings.Contains(resBAfter.AdditionalContext, "Switched hook injection") {
		t.Fatalf("expected recent sibling touch & file decision in AdditionalContext, got %q", resBAfter.AdditionalContext)
	}
}

func TestCoordinatorShellBarrierSerializesMutatingCommandsOnly(t *testing.T) {
	coord := newThreadCoordinator()
	coord.shellWaitTimeout = 250 * time.Millisecond

	coord.RegisterRun("run-A", "chat-A", "Thread A", "proj-1", "", "claude", "Opus", nil)
	coord.RegisterRun("run-B", "chat-B", "Thread B", "proj-1", "", "gemini", "Neon", nil)

	// Read-only commands never block.
	if !isReadOnlyShellCommand("git status") || !isReadOnlyShellCommand("rg foo internal/") {
		t.Fatalf("expected git status and rg to be read-only")
	}
	if isReadOnlyShellCommand("go test ./...") || isReadOnlyShellCommand("git status > out.txt") {
		t.Fatalf("expected go test and redirected commands to require shell barrier")
	}

	// Run A starts `go test ./...`
	resA := coord.HandlePreTool(context.Background(), hookRequest{
		RunID:      "run-A",
		ChatID:     "chat-A",
		ProjectID:  "proj-1",
		ToolName:   "Bash",
		ToolCallID: "call-1",
		ToolInput:  map[string]any{"command": "go test ./..."},
	}, "", nil)
	if resA.Decision != "allow" {
		t.Fatalf("expected run-A shell barrier allow, got %+v", resA)
	}

	// Run B running read-only `git diff` passes immediately.
	resBRead := coord.HandlePreTool(context.Background(), hookRequest{
		RunID:     "run-B",
		ChatID:    "chat-B",
		ProjectID: "proj-1",
		ToolName:  "run_command",
		ToolInput: map[string]any{"CommandLine": "git diff"},
	}, "", nil)
	if resBRead.Decision != "allow" {
		t.Fatalf("expected read-only shell command to bypass barrier, got %+v", resBRead)
	}

	// Run B running `npm run build` waits until Run A finishes PostToolUse.
	go func() {
		time.Sleep(40 * time.Millisecond)
		coord.HandlePostTool(hookRequest{
			RunID:      "run-A",
			ChatID:     "chat-A",
			ProjectID:  "proj-1",
			ToolName:   "Bash",
			ToolCallID: "call-1",
		}, "")
	}()
	start := time.Now()
	resBMut := coord.HandlePreTool(context.Background(), hookRequest{
		RunID:      "run-B",
		ChatID:     "chat-B",
		ProjectID:  "proj-1",
		ToolName:   "run_command",
		ToolCallID: "call-2",
		ToolInput:  map[string]any{"CommandLine": "npm run build"},
	}, "", nil)
	if resBMut.Decision != "allow" {
		t.Fatalf("expected run-B mutating command to proceed after run-A released barrier, got %+v", resBMut)
	}
	if time.Since(start) < 25*time.Millisecond {
		t.Fatalf("expected run-B to wait for run-A shell barrier release")
	}
}

func TestMCPMultiThreadAndFileContextTools(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	projDir := t.TempDir()
	proj, err := st.CreateProject(store.CreateProjectInput{Name: "Steel", Folder: projDir})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	chatA, _ := st.CreateChat(proj.ID, "Backend Lock Thread", "claude", "opus", "high")
	chatB, _ := st.CreateChat(proj.ID, "Frontend Thread", "cursor", "sonnet", "high")
	_, _ = st.AppendChatMessage(store.ChatMessageRecord{ChatID: chatA.ID, Role: "user", Text: "Implement hard pre-tool file locks"})
	_, _ = st.AppendChatMessage(store.ChatMessageRecord{ChatID: chatA.ID, Role: "assistant", Text: "Added coordinator.go and hook endpoints"})

	r := NewRunner(st)
	r.coordinator.fileWaitTimeout = 80 * time.Millisecond
	r.coordinator.RegisterRun("run-A", chatA.ID, chatA.Title, proj.ID, proj.Folder, "claude", "Opus", nil)
	r.coordinator.RegisterRun("run-B", chatB.ID, chatB.Title, proj.ID, proj.Folder, "cursor", "Sonnet", nil)

	// Acquire a lock for run-A on internal/agent/agent.go
	res := r.coordinator.HandlePreTool(context.Background(), hookRequest{
		RunID:     "run-A",
		ChatID:    chatA.ID,
		ProjectID: proj.ID,
		ToolName:  "Edit",
		ToolInput: map[string]any{"file_path": filepath.Join(proj.Folder, "internal", "agent", "agent.go")},
	}, proj.Folder, st)
	if res.Decision != "allow" {
		t.Fatalf("expected lock acquire for run-A, got %+v", res)
	}

	baseURL := r.ensureBridge()
	endpointA := buildMCPEndpointURL(baseURL, proj.ID, "run-A", chatA.ID)
	headersA := buildMCPHeaders(proj.ID, "run-A", chatA.ID)
	endpointB := buildMCPEndpointURL(baseURL, proj.ID, "run-B", chatB.ID)
	headersB := buildMCPHeaders(proj.ID, "run-B", chatB.ID)

	// 1) Write 6 file context decisions via MCP write_file_context
	for i := 1; i <= 6; i++ {
		_, body := postMCP(t, endpointA, headersA, map[string]any{
			"jsonrpc": "2.0",
			"id":      i,
			"method":  "tools/call",
			"params": map[string]any{
				"name": "write_file_context",
				"arguments": map[string]any{
					"file_path": "internal/agent/agent.go",
					"decision":  fmt.Sprintf("Decision #%d on agent.go", i),
				},
			},
		})
		var entry store.FileContextEntry
		if isErr := decodeToolCallJSON(t, body, &entry); isErr || entry.FilePath != "internal/agent/agent.go" {
			t.Fatalf("write_file_context(%d) failed: isErr=%v entry=%+v", i, isErr, entry)
		}
	}

	// 2) get_file_context returns only the latest 5 decisions by default + live lock owner
	_, body := postMCP(t, endpointB, headersB, map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "get_file_context",
			"arguments": map[string]any{"file_path": "internal/agent/agent.go"},
		},
	})
	var fcResp struct {
		FilePath string                   `json:"filePath"`
		Entries  []store.FileContextEntry `json:"entries"`
		Total    int                      `json:"total"`
		HasMore  bool                     `json:"hasMore"`
		Lock     FileLockStatus           `json:"lock"`
	}
	if isErr := decodeToolCallJSON(t, body, &fcResp); isErr {
		t.Fatalf("get_file_context failed: %s", string(body))
	}
	if len(fcResp.Entries) != 5 || fcResp.Total != 6 || !fcResp.HasMore {
		t.Fatalf("expected 5/6 decisions with hasMore=true, got %+v", fcResp)
	}
	if !fcResp.Lock.Locked || fcResp.Lock.OwnerChatID != chatA.ID {
		t.Fatalf("expected live lock owned by chatA, got %+v", fcResp.Lock)
	}

	// 3) get_file_context with offset=5 retrieves the older entry #1
	_, body = postMCP(t, endpointB, headersB, map[string]any{
		"jsonrpc": "2.0",
		"id":      11,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "get_file_context",
			"arguments": map[string]any{"file_path": "internal/agent/agent.go", "offset": 5},
		},
	})
	fcResp = struct {
		FilePath string                   `json:"filePath"`
		Entries  []store.FileContextEntry `json:"entries"`
		Total    int                      `json:"total"`
		HasMore  bool                     `json:"hasMore"`
		Lock     FileLockStatus           `json:"lock"`
	}{}
	if isErr := decodeToolCallJSON(t, body, &fcResp); isErr || len(fcResp.Entries) != 1 || fcResp.HasMore || !strings.Contains(fcResp.Entries[0].Decision, "Decision #1") {
		t.Fatalf("expected older Decision #1 at offset=5, got %+v", fcResp)
	}

	// 4) list_active_threads shows both active threads and run-A's locked file
	_, body = postMCP(t, endpointB, headersB, map[string]any{
		"jsonrpc": "2.0",
		"id":      12,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "list_active_threads",
			"arguments": map[string]any{},
		},
	})
	var threadsResp struct {
		Count   int                    `json:"count"`
		Threads []ActiveThreadSnapshot `json:"threads"`
	}
	if isErr := decodeToolCallJSON(t, body, &threadsResp); isErr || threadsResp.Count != 2 {
		t.Fatalf("list_active_threads failed: isErr=%v resp=%+v", isErr, threadsResp)
	}

	// 5) get_thread_context returns live state + message digest + file decisions for chatA
	_, body = postMCP(t, endpointB, headersB, map[string]any{
		"jsonrpc": "2.0",
		"id":      13,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "get_thread_context",
			"arguments": map[string]any{"chat_id": chatA.ID},
		},
	})
	var ctxResp struct {
		IsActive       bool                     `json:"isActive"`
		RecentMessages []map[string]any         `json:"recentMessages"`
		FileDecisions  []store.FileContextEntry `json:"fileDecisions"`
	}
	if isErr := decodeToolCallJSON(t, body, &ctxResp); isErr || !ctxResp.IsActive || len(ctxResp.RecentMessages) != 2 || len(ctxResp.FileDecisions) != 6 {
		t.Fatalf("get_thread_context failed: isErr=%v resp=%+v", isErr, ctxResp)
	}

	// 6) release_file_lock by run-A frees the file immediately
	_, body = postMCP(t, endpointA, headersA, map[string]any{
		"jsonrpc": "2.0",
		"id":      14,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "release_file_lock",
			"arguments": map[string]any{"file_path": "internal/agent/agent.go"},
		},
	})
	var relResp struct {
		Released []string `json:"released"`
	}
	if isErr := decodeToolCallJSON(t, body, &relResp); isErr || len(relResp.Released) != 1 {
		t.Fatalf("release_file_lock failed: isErr=%v resp=%+v", isErr, relResp)
	}
	if info := r.coordinator.FileLockInfo(proj.ID, proj.Folder, "internal/agent/agent.go"); info.Locked {
		t.Fatalf("expected file lock to be released, got %+v", info)
	}
}

func TestHookScriptEndToEndAllProviders(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH")
	}

	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	projDir := t.TempDir()
	proj, err := st.CreateProject(store.CreateProjectInput{Name: "Steel", Folder: projDir})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	r := NewRunner(st)
	r.coordinator.fileWaitTimeout = 80 * time.Millisecond
	r.coordinator.RegisterRun("run-holder", "chat-holder", "Holder Thread", proj.ID, proj.Folder, "claude", "Opus", nil)
	r.coordinator.RegisterRun("run-contender", "chat-contender", "Contender Thread", proj.ID, proj.Folder, "cursor", "Sonnet", nil)
	baseURL := r.ensureBridge()

	scriptPath, err := ensureHookScript(filepath.Join(dir, "mcp"))
	if err != nil {
		t.Fatalf("ensureHookScript: %v", err)
	}

	runHook := func(phase, provider, runID, chatID, stdinJSON string) map[string]any {
		t.Helper()
		cmd := exec.Command(nodeBin, scriptPath, phase, provider)
		cmd.Stdin = strings.NewReader(stdinJSON)
		cmd.Env = append(os.Environ(),
			"STEEL_API_URL="+baseURL,
			"STEEL_PROJECT_ID="+proj.ID,
			"STEEL_RUN_ID="+runID,
			"STEEL_CHAT_ID="+chatID,
		)
		var out, errBuf bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errBuf
		if err := cmd.Run(); err != nil {
			t.Fatalf("node hook (%s/%s) failed: %v stderr=%s", phase, provider, err, errBuf.String())
		}
		var parsed map[string]any
		if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
			t.Fatalf("invalid hook JSON (%s/%s): %q err=%v", phase, provider, out.String(), err)
		}
		return parsed
	}

	// 1) Claude holder acquires lock on shared.go -> allow
	claudeAllow := runHook("pre", "claude", "run-holder", "chat-holder", `{"tool_name":"Edit","tool_use_id":"u1","tool_input":{"file_path":"shared.go"}}`)
	hso, _ := claudeAllow["hookSpecificOutput"].(map[string]any)
	if hso["permissionDecision"] != "allow" {
		t.Fatalf("expected claude allow, got %+v", claudeAllow)
	}

	// 2) Cursor contender tries to edit shared.go -> hard deny with BOTH user_message and agent_message!
	cursorDeny := runHook("pre", "cursor", "run-contender", "chat-contender", `{"tool_name":"StrReplace","tool_use_id":"c1","tool_input":{"path":"shared.go"}}`)
	if cursorDeny["permission"] != "deny" ||
		!strings.Contains(fmt.Sprint(cursorDeny["agent_message"]), "Holder Thread") ||
		!strings.Contains(fmt.Sprint(cursorDeny["user_message"]), "Holder Thread") {
		t.Fatalf("expected cursor hard deny with user_message & agent_message naming Holder Thread, got %+v", cursorDeny)
	}

	// 2b) Cursor postToolUseFailure on denied file edit does NOT pollute contender's recentFiles.
	_ = runHook("post-failure", "cursor", "run-contender", "chat-contender", `{"tool_name":"StrReplace","tool_use_id":"c1","tool_input":{"path":"shared.go"}}`)
	if snap, ok := r.coordinator.FindActiveThreadByChatOrRun("chat-contender", "run-contender"); !ok || len(snap.RecentFiles) != 0 {
		t.Fatalf("expected failed/denied edit not to pollute recentFiles, got %+v", snap)
	}

	// 2c) Claude Bash failure releases shell barrier via post-failure hook so sibling is not wedged.
	claudeShell := runHook("pre", "claude", "run-holder", "chat-holder", `{"tool_name":"Bash","tool_use_id":"b1","tool_input":{"command":"wails3 generate bindings"}}`)
	hsoShell, _ := claudeShell["hookSpecificOutput"].(map[string]any)
	if hsoShell["permissionDecision"] != "allow" {
		t.Fatalf("expected claude shell allow, got %+v", claudeShell)
	}
	_ = runHook("post-failure", "claude", "run-holder", "chat-holder", `{"tool_name":"Bash","tool_use_id":"b1","tool_input":{"command":"wails3 generate bindings"}}`)
	if snap, ok := r.coordinator.FindActiveThreadByChatOrRun("chat-holder", "run-holder"); !ok || snap.ShellBusy {
		t.Fatalf("expected post-failure hook to release claude shell barrier, got %+v", snap)
	}

	// 3) Gemini (agy) contender tries to edit shared.go -> strict protojson hard deny!
	geminiDeny := runHook("pre", "gemini", "run-contender", "chat-contender", `{"toolCall":{"id":"g1","name":"replace_file_content","args":{"TargetFile":"shared.go"}}}`)
	if geminiDeny["decision"] != "deny" || !strings.Contains(fmt.Sprint(geminiDeny["reason"]), "Holder Thread") {
		t.Fatalf("expected gemini hard deny naming Holder Thread, got %+v", geminiDeny)
	}

	// 4) Gemini post-tool outputs clean empty protojson object {}
	geminiPost := runHook("post", "gemini", "run-holder", "chat-holder", `{"toolCall":{"id":"g1","name":"replace_file_content","args":{"TargetFile":"shared.go"}}}`)
	if len(geminiPost) != 0 {
		t.Fatalf("expected empty {} for gemini post-tool, got %+v", geminiPost)
	}
}

func TestCoordinatorBuildTestShellDoesNotBlockFileEditsAndSedBlocked(t *testing.T) {
	coord := newThreadCoordinator()
	coord.fileWaitTimeout = 100 * time.Millisecond
	coord.shellWaitTimeout = 150 * time.Millisecond

	coord.RegisterRun("run-A", "chat-A", "Thread A", "proj-1", "/repo", "claude", "Opus", nil)
	coord.RegisterRun("run-B", "chat-B", "Thread B", "proj-1", "/repo", "cursor", "Neon", nil)

	// 1) Run A runs `npm run build` (build/test tier) -> does NOT block Run B's file edit.
	resBuild := coord.HandlePreTool(context.Background(), hookRequest{
		RunID:      "run-A",
		ChatID:     "chat-A",
		ProjectID:  "proj-1",
		ToolName:   "Bash",
		ToolCallID: "s1",
		ToolInput:  map[string]any{"command": "npm run check; if ($?) { npm run build }"},
	}, "/repo", nil)
	if resBuild.Decision != "allow" {
		t.Fatalf("expected build/test shell allow, got %+v", resBuild)
	}
	resEditDuringBuild := coord.HandlePreTool(context.Background(), hookRequest{
		RunID:     "run-B",
		ChatID:    "chat-B",
		ProjectID: "proj-1",
		ToolName:  "StrReplace",
		ToolInput: map[string]any{"path": "frontend/src/taskFilter.test.ts"},
	}, "/repo", nil)
	if resEditDuringBuild.Decision != "allow" {
		t.Fatalf("expected sibling file edit to proceed during build/test shell command, got %+v", resEditDuringBuild)
	}
	coord.HandlePostTool(hookRequest{
		RunID:      "run-A",
		ChatID:     "chat-A",
		ProjectID:  "proj-1",
		ToolName:   "Bash",
		ToolCallID: "s1",
	}, "/repo")

	// 2) Run A runs workspace-mutating `wails3 generate bindings` -> DOES block Run B's file edit.
	resMut := coord.HandlePreTool(context.Background(), hookRequest{
		RunID:      "run-A",
		ChatID:     "chat-A",
		ProjectID:  "proj-1",
		ToolName:   "Bash",
		ToolCallID: "s2",
		ToolInput:  map[string]any{"command": "wails3 generate bindings -clean=true -ts -i"},
	}, "/repo", nil)
	if resMut.Decision != "allow" {
		t.Fatalf("expected workspace-mutating shell allow, got %+v", resMut)
	}
	resEditDuringMut := coord.HandlePreTool(context.Background(), hookRequest{
		RunID:     "run-B",
		ChatID:    "chat-B",
		ProjectID: "proj-1",
		ToolName:  "StrReplace",
		ToolInput: map[string]any{"path": "frontend/src/App.svelte"},
	}, "/repo", nil)
	if resEditDuringMut.Decision != "deny" || !strings.Contains(resEditDuringMut.Reason, "mutating shell command") {
		t.Fatalf("expected sibling file edit to be blocked during workspace-mutating shell command, got %+v", resEditDuringMut)
	}
	coord.HandlePostTool(hookRequest{
		RunID:      "run-A",
		ChatID:     "chat-A",
		ProjectID:  "proj-1",
		ToolName:   "Bash",
		ToolCallID: "s2",
		Failed:     true,
	}, "/repo")

	// 3) Run A attempting in-place repo `sed -i` while Run B shares the workspace is denied.
	resSed := coord.HandlePreTool(context.Background(), hookRequest{
		RunID:     "run-A",
		ChatID:    "chat-A",
		ProjectID: "proj-1",
		ToolName:  "Bash",
		ToolInput: map[string]any{"command": `sed -i "s/foo/bar/" frontend/src/TasksView.svelte`},
	}, "/repo", nil)
	if resSed.Decision != "deny" || !strings.Contains(resSed.Reason, "Edit/Write/StrReplace") {
		t.Fatalf("expected repo sed -i to be denied while sibling active, got %+v", resSed)
	}
}

func TestGetThreadContextRendersActiveCheckpointAsStreaming(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	proj, err := st.CreateProject(store.CreateProjectInput{Name: "Steel", Folder: t.TempDir()})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	chatA, _ := st.CreateChat(proj.ID, "Streaming Thread", "cursor", "neon", "high")
	_, _ = st.AppendChatMessage(store.ChatMessageRecord{ChatID: chatA.ID, Role: "user", Text: "Build feature"})
	_, _ = st.AppendChatMessage(store.ChatMessageRecord{ChatID: chatA.ID, Role: "assistant", Error: interruptedRunError})

	r := NewRunner(st)
	r.coordinator.RegisterRun("run-A", chatA.ID, chatA.Title, proj.ID, proj.Folder, "cursor", "Neon", nil)
	baseURL := r.ensureBridge()
	endpoint := buildMCPEndpointURL(baseURL, proj.ID, "run-B", "chat-B")
	headers := buildMCPHeaders(proj.ID, "run-B", "chat-B")

	_, body := postMCP(t, endpoint, headers, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "get_thread_context",
			"arguments": map[string]any{"chat_id": chatA.ID},
		},
	})
	var resp struct {
		IsActive       bool             `json:"isActive"`
		RecentMessages []map[string]any `json:"recentMessages"`
	}
	if isErr := decodeToolCallJSON(t, body, &resp); isErr || !resp.IsActive || len(resp.RecentMessages) != 2 {
		t.Fatalf("get_thread_context failed: isErr=%v resp=%+v", isErr, resp)
	}
	if got := fmt.Sprint(resp.RecentMessages[1]["excerpt"]); got != "(streaming in progress)" {
		t.Fatalf("expected active checkpoint excerpt '(streaming in progress)', got %q", got)
	}
}

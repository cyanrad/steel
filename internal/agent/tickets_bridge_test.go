package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"steel/internal/store"
)

func TestReferencedTaskImages(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p, err := st.CreateProject(store.CreateProjectInput{Name: "Screens", Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	attach := func(name string) store.ChatAttachment {
		t.Helper()
		image, err := st.SaveChatAttachment(p.ID, name, "iVBORw0KGgo=")
		if err != nil {
			t.Fatal(err)
		}
		return image
	}
	before, after, direct := attach("before.png"), attach("after.png"), attach("chat.png")
	task, err := st.CreateTicket(store.CreateTicketInput{
		ProjectID: p.ID, Title: "Review layout", Status: store.StatusTodo,
		Importance: store.ImportanceValuable, Urgency: store.UrgencyLater,
		Images: []store.ChatAttachment{before, after},
	})
	if err != nil {
		t.Fatal(err)
	}
	refs := referencedTickets(st, p.ID, []string{task.ID, "deleted", task.ID})
	if len(refs) != 1 || len(referencedTickets(st, "other", []string{task.ID})) != 0 {
		t.Fatalf("unexpected task resolution: %+v", refs)
	}
	prefix, dir := buildAttachmentsPromptPrefix(st, p.ID, nil, refs...)
	if dir != st.ChatAttachmentsDir(p.ID) || !strings.Contains(prefix, "Read tool") ||
		!strings.Contains(prefix, task.Title) || !strings.Contains(prefix, filepath.Join(dir, before.FileName)) ||
		!strings.Contains(prefix, filepath.Join(dir, after.FileName)) {
		t.Fatalf("task-only image context: %q, directory %q", prefix, dir)
	}
	mixed, _ := buildAttachmentsPromptPrefix(st, p.ID, []store.ChatAttachment{direct, before}, refs...)
	if strings.Count(mixed, before.FileName) != 1 || !strings.Contains(mixed, direct.FileName) {
		t.Fatalf("combined chat and task attachments: %q", mixed)
	}
	r := NewRunner(st)
	args, _ := json.Marshal(map[string]string{"ticket_id": task.ID})
	result := r.executeMCPTool(context.Background(), "get_ticket", args, mcpCallContext{projectID: p.ID})
	var response struct {
		ImageContext string `json:"imageContext"`
	}
	if result.IsError || len(result.Content) == 0 || json.Unmarshal([]byte(result.Content[0].Text), &response) != nil || response.ImageContext != prefix {
		t.Fatalf("get_ticket image context: %+v", result)
	}
}

func TestTicketBridgeNonBlockingPersistentApprovals(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer st.Close()
	projDir := t.TempDir()
	proj, err := st.CreateProject(store.CreateProjectInput{Name: "TestProj", Folder: projDir})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	chat, err := st.CreateChat(proj.ID, "Approval Chat", "gemini", "neon", "high")
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	r := NewRunner(st)
	r.mu.Lock()
	r.active["run-1"] = activeRun{cancel: func() {}, chatID: chat.ID, tools: toolsForPrompt("codex", "Create a ticket", false, false)}
	r.mu.Unlock()

	events := make(chan StreamEvent, 16)
	BindEmitter(r, func(ev StreamEvent) {
		events <- ev
	})
	baseURL := r.ensureBridge()
	if baseURL == "" {
		t.Fatalf("expected non-empty bridge URL")
	}

	// A direct POST must not bypass the run's tool permissions.
	denied, err := http.Post(baseURL+"/tickets?projectId="+proj.ID, "application/json", bytes.NewBufferString(`{"title":"Unrequested"}`))
	if err != nil {
		t.Fatal(err)
	}
	denied.Body.Close()
	if denied.StatusCode != http.StatusForbidden {
		t.Fatalf("unexpected create status %d", denied.StatusCode)
	}

	// 1) Create ticket without approval.
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/tickets", bytes.NewBufferString(`{"title":"Build API"}`))
	req.Header.Set("X-Steel-Project", proj.ID)
	req.Header.Set("X-Steel-Run", "run-1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /tickets failed: err=%v resp=%v", err, resp)
	}
	var created store.Ticket
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()

	// 2) Move to in_progress executes immediately without approval.
	req, _ = http.NewRequest(http.MethodPatch, baseURL+"/tickets/"+created.ID, bytes.NewBufferString(`{"status":"in_progress"}`))
	req.Header.Set("X-Steel-Run", "run-1")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH in_progress failed: err=%v resp=%v", err, resp)
	}
	resp.Body.Close()

	// 3) Move to done returns 202 Accepted immediately (non-blocking) and persists the approval in SQLite.
	req, _ = http.NewRequest(http.MethodPatch, baseURL+"/tickets/"+created.ID, bytes.NewBufferString(`{"status":"done"}`))
	req.Header.Set("X-Steel-Run", "run-1")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for non-blocking approval, got err=%v resp=%v", err, resp)
	}
	var queued struct {
		PendingApproval bool   `json:"pendingApproval"`
		ApprovalID      string `json:"approvalId"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&queued)
	resp.Body.Close()
	if !queued.PendingApproval || queued.ApprovalID == "" {
		t.Fatalf("expected pendingApproval response with approvalId, got %+v", queued)
	}

	// Ticket must still be in_progress until user accepts, and approval must be persisted on the chat.
	ticketBefore, err := st.GetTicket(created.ID)
	if err != nil || ticketBefore.Status != store.StatusInProgress {
		t.Fatalf("expected ticket to remain in_progress before approval, got %+v err=%v", ticketBefore, err)
	}
	detail, err := st.GetChat(chat.ID)
	if err != nil || len(detail.PendingApprovals) != 1 {
		t.Fatalf("expected 1 persisted approval on chat, got %+v err=%v", detail.PendingApprovals, err)
	}

	// 4) Even a brand-new Runner (simulating an app restart) can resolve the approval and execute the move.
	restarted := NewRunner(st)
	if err := restarted.ResolveApproval(queued.ApprovalID, true); err != nil {
		t.Fatalf("ResolveApproval(true): %v", err)
	}
	ticketAfter, err := st.GetTicket(created.ID)
	if err != nil || ticketAfter.Status != store.StatusDone {
		t.Fatalf("expected ticket status done after acceptance, got %+v err=%v", ticketAfter, err)
	}
	detail, err = st.GetChat(chat.ID)
	if err != nil || len(detail.PendingApprovals) != 0 {
		t.Fatalf("expected approval to be deleted once answered, got %+v err=%v", detail.PendingApprovals, err)
	}

	// 5) Denying a delete approval removes the prompt and leaves the ticket intact.
	req, _ = http.NewRequest(http.MethodDelete, baseURL+"/tickets/"+created.ID, nil)
	req.Header.Set("X-Steel-Run", "run-1")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for delete approval, got err=%v resp=%v", err, resp)
	}
	_ = json.NewDecoder(resp.Body).Decode(&queued)
	resp.Body.Close()
	if err := restarted.ResolveApproval(queued.ApprovalID, false); err != nil {
		t.Fatalf("ResolveApproval(false): %v", err)
	}
	if _, err := st.GetTicket(created.ID); err != nil {
		t.Fatalf("expected ticket to remain after denying delete, err=%v", err)
	}
	detail, _ = st.GetChat(chat.ID)
	if len(detail.PendingApprovals) != 0 {
		t.Fatalf("expected delete approval to be deleted after denial, got %+v", detail.PendingApprovals)
	}
}

func TestNoRoutineBookkeeping(t *testing.T) {
	if prefix := buildTicketPromptPrefix(nil, "proj", nil, false); prefix != "" {
		t.Fatalf("unexpected overhead %q", prefix)
	}
	if modelPreviewPrefix("Fix the parser") != "" || modelPreviewPrefix("Build a 3D model") == "" {
		t.Fatal("preview guidance should be specific to model requests")
	}
	scope := toolsForPrompt("codex", "Fix the parser and run tests", false, false)
	for _, tool := range steelMCPTools() {
		if scope.advertises(tool.Name) != (tool.Name == "ask_user") {
			t.Errorf("unexpected visibility for %s", tool.Name)
		}
	}
	scope = toolsForPrompt("codex", "Show a checklist", true, true)
	for _, name := range []string{"update_checklist", "get_file_context", "update_ticket"} {
		if !scope.advertises(name) {
			t.Errorf("missing %s", name)
		}
	}
	if scope.advertises("create_ticket") {
		t.Fatal("referencing a ticket must not authorize creation")
	}
}

func TestExplicitTicketCreation(t *testing.T) {
	for _, prompt := range []string{"Create a ticket for login", "Could you please file two Steel tickets?", "Add a subtask: tests", "Make a Steel task to fix it"} {
		if !toolsForPrompt("codex", prompt, false, false).advertises("create_ticket") {
			t.Errorf("missed direct request %q", prompt)
		}
	}
	for _, prompt := range []string{"Never create tickets", "How do I create a ticket?", "Create a ticket button", "Fix this", "Update the ticket", `@"Create a ticket"`, "Explain create_ticket"} {
		if toolsForPrompt("codex", prompt, true, true).advertises("create_ticket") {
			t.Errorf("unexpected authorization %q", prompt)
		}
	}
}

func TestRunnerCancelAllStopsAllActiveRuns(t *testing.T) {
	r := NewRunner(nil)
	ctx1, cancel1 := context.WithCancel(context.Background())
	ctx2, cancel2 := context.WithCancel(context.Background())
	r.mu.Lock()
	r.active["run-1"] = activeRun{cancel: cancel1, chatID: "c1"}
	r.active["run-2"] = activeRun{cancel: cancel2, chatID: "c2"}
	r.mu.Unlock()

	r.CancelAll()

	if ctx1.Err() == nil || ctx2.Err() == nil {
		t.Fatalf("expected all active contexts to be cancelled")
	}
}

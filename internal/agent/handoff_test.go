package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"steel/internal/appdir"
	"steel/internal/store"
)

func TestResolveProviderHandoffAcrossProviders(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "handoff.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.ServiceShutdown()

	proj, err := st.CreateProject(store.CreateProjectInput{Name: "Handoff", Folder: t.TempDir()})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	chat, err := st.CreateChat(proj.ID, "refactor auth", "claude", "opus", "high")
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}

	// Turn 1: user + Claude assistant with tool call logs.
	if _, err := st.AppendChatMessage(store.ChatMessageRecord{
		ChatID: chat.ID,
		Role:   "user",
		Text:   "Refactor the auth middleware to support API keys.",
	}); err != nil {
		t.Fatalf("Append user 1: %v", err)
	}
	partsBytes, _ := json.Marshal([]MessagePart{
		{ID: "p1", Kind: "thinking", Text: "internal hidden scratchpad"},
		{
			ID:   "tool-0",
			Kind: "tool",
			Tool: &ToolCall{
				StepIndex: 0,
				Name:      "Edit",
				Summary:   "internal/auth/middleware.go",
				Output:    "updated VerifyToken to check X-API-Key header",
				Status:    "done",
			},
		},
		{ID: "p2", Kind: "text", Text: "I updated internal/auth/middleware.go to validate X-API-Key headers."},
	})
	claudeMsg, err := st.AppendChatMessage(store.ChatMessageRecord{
		ChatID:     chat.ID,
		Role:       "assistant",
		Text:       "I updated internal/auth/middleware.go to validate X-API-Key headers.",
		PartsJSON:  string(partsBytes),
		ProviderID: "claude",
		ModelName:  "Opus",
		Effort:     "high",
	})
	if err != nil {
		t.Fatalf("Append assistant 1: %v", err)
	}
	if err := st.UpdateChatSession(chat.ID, "claude-conv-1", "claude", "opus", "high"); err != nil {
		t.Fatalf("UpdateChatSession: %v", err)
	}
	if err := st.UpsertChatProviderSession(chat.ID, "claude", "claude-conv-1", claudeMsg.ID); err != nil {
		t.Fatalf("UpsertChatProviderSession claude: %v", err)
	}

	// Case 1: Continuing with Claude resumes natively with no redundant handoff.
	resumeID, handoff, _ := resolveProviderHandoff(st, chat.ID, "claude", "claude-conv-1")
	if resumeID != "claude-conv-1" || handoff != "" {
		t.Fatalf("same-provider continuation: got resume=%q handoff=%q", resumeID, handoff)
	}

	// Case 2: Switching from Claude -> Cursor starts a fresh Cursor session (no Claude ID!) and feeds full transcript + tool logs.
	resumeID, handoff, _ = resolveProviderHandoff(st, chat.ID, "cursor", "claude-conv-1")
	if resumeID != "" {
		t.Fatalf("expected empty resumeID when switching to cursor, got %q", resumeID)
	}
	for _, want := range []string{
		"[Steel Provider Handoff]",
		"Refactor the auth middleware to support API keys.",
		"Assistant (claude / Opus)",
		"- Tool Edit: internal/auth/middleware.go => updated VerifyToken to check X-API-Key header",
		"I updated internal/auth/middleware.go to validate X-API-Key headers.",
	} {
		if !strings.Contains(handoff, want) {
			t.Fatalf("expected handoff to contain %q, got:\n%s", want, handoff)
		}
	}
	if strings.Contains(handoff, "internal hidden scratchpad") {
		t.Fatalf("handoff should omit raw internal thinking blocks, got:\n%s", handoff)
	}

	// Turn 2: Cursor runs and records its own provider session + messages.
	if _, err := st.AppendChatMessage(store.ChatMessageRecord{
		ChatID: chat.ID,
		Role:   "user",
		Text:   "Now add unit tests for API key rejection.",
	}); err != nil {
		t.Fatalf("Append user 2: %v", err)
	}
	cursorMsg, err := st.AppendChatMessage(store.ChatMessageRecord{
		ChatID:     chat.ID,
		Role:       "assistant",
		Text:       "Added TestRejectInvalidAPIKey in internal/auth/middleware_test.go and ran go test.",
		ProviderID: "cursor",
		ModelName:  "Auto",
	})
	if err != nil {
		t.Fatalf("Append assistant 2: %v", err)
	}
	if err := st.UpsertChatProviderSession(chat.ID, "cursor", "cursor-conv-2", cursorMsg.ID); err != nil {
		t.Fatalf("UpsertChatProviderSession cursor: %v", err)
	}

	// Case 3: Switching back Cursor -> Claude resumes Claude's native session AND injects ONLY Cursor's delta turns.
	resumeID, handoff, _ = resolveProviderHandoff(st, chat.ID, "claude", "cursor-conv-2")
	if resumeID != "claude-conv-1" {
		t.Fatalf("expected Claude native session to resume, got %q", resumeID)
	}
	if !strings.Contains(handoff, "Activity Since Your Last Turn") {
		t.Fatalf("expected delta handoff header, got:\n%s", handoff)
	}
	if !strings.Contains(handoff, "Now add unit tests for API key rejection.") ||
		!strings.Contains(handoff, "Added TestRejectInvalidAPIKey") {
		t.Fatalf("expected Cursor's delta turns in handoff, got:\n%s", handoff)
	}
	if strings.Contains(handoff, "Refactor the auth middleware to support API keys.") {
		t.Fatalf("delta handoff should not duplicate turns Claude already saw, got:\n%s", handoff)
	}
}

func TestResumeAfterWorkDirChangeOrRewind(t *testing.T) {
	for _, action := range []string{"workdir", "rewind"} {
		t.Run(action, func(t *testing.T) {
			st, err := store.Open(filepath.Join(t.TempDir(), "resume.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			project, err := st.CreateProject(store.CreateProjectInput{Name: "Resume", Folder: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			chat, err := st.CreateChat(project.ID, "Resume", "cursor", "auto", "")
			if err != nil {
				t.Fatal(err)
			}
			user, err := st.AppendChatMessage(store.ChatMessageRecord{ChatID: chat.ID, Role: "user", Text: "Keep me"})
			if err != nil {
				t.Fatal(err)
			}
			reply, err := st.AppendChatMessage(store.ChatMessageRecord{
				ChatID: chat.ID, Role: "assistant", Text: "Original reply", CreatedAt: user.CreatedAt,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.UpsertChatProviderSession(chat.ID, "cursor", "old-session", reply.ID); err != nil {
				t.Fatal(err)
			}
			if got := store.CurrentProviderConversation(st, chat.ID, "cursor"); got != "old-session" {
				t.Fatalf("expected latest row at the same timestamp, got %q", got)
			}
			if action == "workdir" {
				dir := t.TempDir()
				updated, err := st.SetChatWorkDir(chat.ID, dir)
				if err != nil || updated.WorkDir != dir || updated.Title != chat.Title {
					t.Fatalf("workdir summary: %+v, %v", updated, err)
				}
			} else if err := st.RewindChatMessages(chat.ID, 1); err != nil {
				t.Fatal(err)
			}
			id, prefix, _ := resolveProviderHandoff(st, chat.ID, "cursor", "old-session")
			if id != "" || !strings.Contains(prefix, "Keep me") || strings.Contains(prefix, "Original reply") != (action == "workdir") {
				t.Fatalf("got session %q and history %q", id, prefix)
			}
		})
	}
}

func TestBranchHandoffStartsFreshAtUserMessage(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "branch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	project, err := st.CreateProject(store.CreateProjectInput{Name: "Branches", Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	source, err := st.CreateChat(project.ID, "Original", "cursor", "auto", "")
	if err != nil {
		t.Fatal(err)
	}
	attachment, err := st.SaveChatAttachment(project.ID, "table.csv", "YSxiCjEsMgo=")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal([]store.ChatAttachment{attachment})
	user, err := st.AppendChatMessage(store.ChatMessageRecord{
		ChatID: source.ID, Role: "user", Text: "Compare these", AttachmentsJSON: string(data),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendChatMessage(store.ChatMessageRecord{ChatID: source.ID, Role: "assistant", Text: "Later reply"}); err != nil {
		t.Fatal(err)
	}
	branch, err := st.BranchChat(source.ID, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"cursor", "claude", "gemini"} {
		id, prefix, dir := resolveProviderHandoff(st, branch.ID, provider, "original-session")
		if id != "" || dir != st.ChatAttachmentsDir(project.ID) || !strings.Contains(prefix, "Compare these") ||
			!strings.Contains(prefix, attachment.FileName) || strings.Contains(prefix, "Later reply") {
			t.Errorf("%s got session %q and history %q", provider, id, prefix)
		}
	}
}

func TestResolveProviderHandoffLegacyChat(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "legacy-handoff.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.ServiceShutdown()

	proj, err := st.CreateProject(store.CreateProjectInput{Name: "Legacy", Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := st.CreateChat(proj.ID, "old chat", "gemini", "neon", "high")
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpdateChatSession(chat.ID, "gem-conv-9", "gemini", "neon", "high")
	_, _ = st.AppendChatMessage(store.ChatMessageRecord{ChatID: chat.ID, Role: "user", Text: "Build the sidebar"})
	_, _ = st.AppendChatMessage(store.ChatMessageRecord{ChatID: chat.ID, Role: "assistant", ProviderID: "gemini", ModelName: "Neon", Text: "Built sidebar.svelte"})

	// Same provider on legacy chat still resumes natively.
	resumeID, handoff, _ := resolveProviderHandoff(st, chat.ID, "gemini", "gem-conv-9")
	if resumeID != "gem-conv-9" || handoff != "" {
		t.Fatalf("legacy same-provider: got resume=%q handoff=%q", resumeID, handoff)
	}

	// Switching to claude on legacy chat drops gemini's conv ID and hands off history.
	resumeID, handoff, _ = resolveProviderHandoff(st, chat.ID, "claude", "gem-conv-9")
	if resumeID != "" || !strings.Contains(handoff, "Built sidebar.svelte") {
		t.Fatalf("legacy cross-provider: got resume=%q handoff=%q", resumeID, handoff)
	}
}

func TestBuildProviderHandoffBoundsInlineLengthAndWritesOverflow(t *testing.T) {
	var msgs []store.ChatMessageRecord
	msgs = append(msgs, store.ChatMessageRecord{ID: "m0", Role: "user", Text: "INITIAL GOAL: migrate billing service"})
	for i := 1; i <= 12; i++ {
		msgs = append(msgs, store.ChatMessageRecord{
			ID:         "m",
			Role:       "assistant",
			ProviderID: "claude",
			ModelName:  "Opus",
			Text:       strings.Repeat("detailed log line ", 40),
		})
	}
	msgs = append(msgs, store.ChatMessageRecord{ID: "last", Role: "user", Text: "LATEST INSTRUCTION: run final deploy check"})

	var overflowWritten string
	out := buildProviderHandoffPrefix("chat-big", msgs, false, 1500, func(chatID, full string) string {
		overflowWritten = full
		return "/tmp/steel-handoff-chat-big.md"
	})

	if overflowWritten == "" {
		t.Fatalf("expected overflow transcript writer to be called")
	}
	if !strings.Contains(out, "INITIAL GOAL: migrate billing service") {
		t.Fatalf("expected opening turn preserved, got:\n%s", out)
	}
	if !strings.Contains(out, "LATEST INSTRUCTION: run final deploy check") {
		t.Fatalf("expected latest turn preserved, got:\n%s", out)
	}
	if !strings.Contains(out, "/tmp/steel-handoff-chat-big.md") {
		t.Fatalf("expected overflow file path referenced in omission note, got:\n%s", out)
	}
	if len(out) > 2200 {
		t.Fatalf("expected bounded inline handoff, got len=%d", len(out))
	}
}

func TestGlobalAgentsPrefixAndHandoffDir(t *testing.T) {
	home := filepath.Join(t.TempDir(), ".steel")
	paths, err := appdir.EnsureLayout(home, "")
	if err != nil {
		t.Fatalf("EnsureLayout: %v", err)
	}

	// Untouched starter AGENTS.md should not add noise to prompts.
	if got := buildGlobalAgentsPrefix(paths.Root); got != "" {
		t.Fatalf("expected empty prefix for starter AGENTS.md, got %q", got)
	}

	st, err := store.Open(paths.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if initial, err := st.GetGlobalContext(); err != nil || initial != "" {
		t.Fatalf("expected an empty editor for the starter file, got %q, %v", initial, err)
	}
	// Settings edits apply on the next turn without restarting the runner.
	const rules = "# Global Rules\nPrefer Go stdlib.\n"
	if err := st.SaveGlobalContext("", rules); err != nil {
		t.Fatal(err)
	}
	got := buildGlobalAgentsPrefix(paths.Root)
	if !strings.Contains(got, "Prefer Go stdlib.") || !strings.Contains(got, paths.AgentsMD) {
		t.Fatalf("expected global AGENTS.md content in prefix, got %q", got)
	}
	if err := st.SaveGlobalContext(rules, ""); err != nil {
		t.Fatal(err)
	}
	if got := buildGlobalAgentsPrefix(paths.Root); got != "" {
		t.Fatalf("cleared context still injected: %q", got)
	}

	// Overflow transcripts land under ~/.steel/handoffs/ instead of %TEMP%.
	overflow := writeHandoffOverflowFile(paths.Root, "chat-42", "full log body")
	if !strings.HasPrefix(overflow, paths.HandoffsDir) {
		t.Fatalf("expected overflow under %q, got %q", paths.HandoffsDir, overflow)
	}
	data, err := os.ReadFile(overflow)
	if err != nil || string(data) != "full log body" {
		t.Fatalf("overflow file contents mismatch: %q err=%v", string(data), err)
	}
}

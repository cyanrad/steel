package agent

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"steel/internal/store"
)

func TestTitleQuota(t *testing.T) {
	for _, tc := range []struct {
		usage ProviderUsage
		want  bool
	}{
		{ProviderUsage{}, false},
		{ProviderUsage{Available: true, OverallUsedPct: 89.99}, true},
		{ProviderUsage{Available: true, OverallUsedPct: 90}, false},
		{ProviderUsage{Available: true, DualRing: true, SessionUsedPct: 90}, false},
		{parseClaudeUsageJSON([]byte(`{"seven_day":{"utilization":95}}`)), false},
		{parseClaudeUsageJSON([]byte(`{"seven_day":{"utilization":85}}`)), true},
		{parseClaudeUsageJSON([]byte(`{"five_hour":{"utilization":0},"seven_day":{"utilization":95}}`)), true},
	} {
		if titleQuotaOK(tc.usage) != tc.want {
			t.Errorf("quota %+v: want eligible=%v", tc.usage, tc.want)
		}
	}
}

func TestTitleOutput(t *testing.T) {
	for raw, want := range map[string]string{
		`{"response":"Queue ordering"}`:                              "Queue ordering",
		"notice\n{\"result\":\"New title\",\"subtype\":\"success\"}": "New title",
		`{"is_error":true,"result":"Usage exhausted"}`:               "",
		`{"error":{"code":429},"response":"Try later"}`:              "",
		`{"result":"First\nSecond"}`:                                 "",
		`not JSON`:                                                   "",
	} {
		if got := parseTitleOutput([]byte(raw)); got != want {
			t.Errorf("parseTitleOutput(%s) = %q, want %q", raw, got, want)
		}
	}
}

func TestDynamicChatTitle(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "titles.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.ServiceShutdown()
	project, err := st.CreateProject(store.CreateProjectInput{Name: "Titles", Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := st.CreateChat(project.ID, "Seed", "gemini", "neon", "high")
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.SaveModelConfig(store.ModelConfig{
		DefaultProviderID: "cursor", DefaultModelID: "astra", DefaultEffort: "low",
		ProviderDefaults: map[string]string{"cursor": "auto", "claude": "sonnet"},
		ProviderEfforts:  map[string]string{"claude": "medium"},
	})
	if err != nil {
		t.Fatal(err)
	}
	send := func(text string) string {
		t.Helper()
		msg, err := st.AppendChatMessage(store.ChatMessageRecord{ChatID: chat.ID, Role: "user", Text: text})
		if err != nil {
			t.Fatal(err)
		}
		return msg.ID
	}
	check := func(want string) {
		t.Helper()
		detail, err := st.GetChat(chat.ID)
		if err != nil || detail.Chat.Title != want {
			t.Fatalf("want %q, got %q (%v)", want, detail.Chat.Title, err)
		}
	}
	r := NewRunner(st)
	r.usageFetcher = func(id string) ProviderUsage {
		return ProviderUsage{Available: true, DualRing: id == "gemini", SessionUsedPct: 94}
	}
	var events []string
	var summaryEvents []string
	BindEmitter(r, func(ev StreamEvent) {
		if ev.ChatID != chat.ID {
			t.Fatalf("unexpected chat id %+v", ev)
		}
		switch ev.Kind {
		case "chat_renamed":
			events = append(events, ev.Delta)
		case "message_summary":
			summaryEvents = append(summaryEvents, ev.PartID+":"+ev.Delta)
		default:
			t.Fatalf("unexpected event %+v", ev)
		}
	})
	fail := func(context.Context, titleModel, string) string { return "" }
	r.generateChatTitle(chat.ID, send("initial"), "initial", fail)
	check("Seed")
	var calls []titleModel
	r.generateChatTitle(chat.ID, send("latest request"), "latest request", func(ctx context.Context, m titleModel, prompt string) string {
		calls = append(calls, m)
		if !strings.Contains(prompt, `"latest request"`) {
			t.Fatal("missing current user message")
		}
		if m.provider == "cursor" {
			// The main agent starts streaming before title generation finishes.
			if _, err := st.AppendChatMessage(store.ChatMessageRecord{
				ChatID: chat.ID, Role: "assistant", Error: interruptedRunError,
			}); err != nil {
				t.Fatal(err)
			}
			return ""
		}
		return "Updated title"
	})
	want := []titleModel{{"cursor", "gpt-6.3-astra-low", EffortLow}, {"claude", "claude-sonnet-5-6", EffortMedium}}
	if !slices.Equal(calls, want) {
		t.Fatalf("got %+v, want %+v", calls, want)
	}
	check("Updated title")

	cfg, err := st.GetModelConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.TitleProviderID, cfg.TitleModelID, cfg.TitleEffort = "claude", "haiku", "low"
	setEnabled := func(enabled bool) {
		t.Helper()
		cfg.DisableTitleGeneration = !enabled
		if _, err := st.SaveModelConfig(cfg); err != nil {
			t.Fatal(err)
		}
	}
	setEnabled(true)
	r.generateChatTitle(chat.ID, send("next"), "next", func(_ context.Context, m titleModel, _ string) string {
		if m != (titleModel{"claude", "haiku", EffortLow}) {
			t.Fatalf("title override not used: %+v", m)
		}
		setEnabled(false)
		return "Disabled mid-request"
	})
	check("Updated title")
	fetch := r.usageFetcher
	r.usageFetcher = func(string) ProviderUsage {
		t.Fatal("disabled generation must not query usage")
		return ProviderUsage{}
	}
	r.generateChatTitle(chat.ID, send("next"), "next", func(context.Context, titleModel, string) string {
		t.Fatal("disabled generation must not launch an agent")
		return ""
	})
	r.usageFetcher = fetch
	setEnabled(true)

	r.generateChatTitle(chat.ID, send("next"), "next", func(context.Context, titleModel, string) string {
		send("newer request")
		return "Stale"
	})
	check("Updated title")
	r.generateChatTitle(chat.ID, send("edit me"), "edit me", func(context.Context, titleModel, string) string {
		if err := st.RewindChatMessages(chat.ID, 0); err != nil {
			t.Fatal(err)
		}
		return "Rewound"
	})
	check("Updated title")
	r.generateChatTitle(chat.ID, send("next"), "next", func(context.Context, titleModel, string) string {
		if _, err := st.RenameChat(chat.ID, "Manual"); err != nil {
			t.Fatal(err)
		}
		return "Overwrite"
	})
	r.generateChatTitle(chat.ID, send("next"), "next", func(context.Context, titleModel, string) string {
		t.Fatal("manual titles must skip generation")
		return ""
	})
	check("Manual")
	if !slices.Equal(events, []string{"Updated title"}) {
		t.Fatalf("unexpected rename events: %v", events)
	}
	if len(summaryEvents) == 0 || !strings.HasSuffix(summaryEvents[0], ":Updated title") {
		t.Fatalf("expected message_summary event for generated title, got %v", summaryEvents)
	}
}

func TestBackfillThreadOutline(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "outline.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.ServiceShutdown()
	project, err := st.CreateProject(store.CreateProjectInput{Name: "Outline", Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := st.CreateChat(project.ID, "Manual Chat", "gemini", "neon", "high")
	if err != nil {
		t.Fatal(err)
	}
	// Manually lock chat title to verify backfill never overwrites chats.title.
	if _, err := st.RenameChat(chat.ID, "Manual Chat"); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(st)
	r.usageFetcher = func(string) ProviderUsage {
		return ProviderUsage{Available: true, OverallUsedPct: 10}
	}

	// Below threshold (4 messages): must NOT invoke titling agent.
	u1, _ := st.AppendChatMessage(store.ChatMessageRecord{ChatID: chat.ID, Role: "user", Text: "First prompt", Summary: "Already titled"})
	_, _ = st.AppendChatMessage(store.ChatMessageRecord{ChatID: chat.ID, Role: "assistant", Text: "Reply 1"})
	u2, _ := st.AppendChatMessage(store.ChatMessageRecord{ChatID: chat.ID, Role: "user", Text: "Add CSV table viewer"})
	_, _ = st.AppendChatMessage(store.ChatMessageRecord{ChatID: chat.ID, Role: "assistant", Text: "Reply 2"})

	r.backfillThreadOutline(chat.ID, func(context.Context, titleModel, string) string {
		t.Fatal("backfill must skip threads with fewer than 5 messages")
		return ""
	})

	// 5th message reaches threshold (3 user messages, 2 missing summary: u2 and u3).
	u3, _ := st.AppendChatMessage(store.ChatMessageRecord{ChatID: chat.ID, Role: "user", Text: "Fix inline edit buttons"})

	var emitted map[string]string = map[string]string{}
	BindEmitter(r, func(ev StreamEvent) {
		if ev.Kind == "message_summary" && ev.ChatID == chat.ID {
			emitted[ev.PartID] = ev.Delta
		}
	})

	calls := 0
	r.backfillThreadOutline(chat.ID, func(_ context.Context, _ titleModel, prompt string) string {
		calls++
		if strings.Contains(prompt, u1.ID) {
			t.Fatalf("already-summarized message %s must not be re-summarized", u1.ID)
		}
		if !strings.Contains(prompt, u2.ID) || !strings.Contains(prompt, u3.ID) {
			t.Fatalf("expected missing message IDs in batch prompt: %s", prompt)
		}
		return "```json\n{\n  \"" + u2.ID + "\": \"CSV table viewer\",\n  \"" + u3.ID + "\": \"Fix edit buttons\"\n}\n```"
	})

	if calls != 1 {
		t.Fatalf("expected 1 batched summary call, got %d", calls)
	}
	detail, err := st.GetChat(chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Chat.Title != "Manual Chat" {
		t.Fatalf("backfill must not overwrite manual chat title, got %q", detail.Chat.Title)
	}
	got := map[string]string{}
	for _, m := range detail.Messages {
		if m.Role == "user" {
			got[m.ID] = m.Summary
		}
	}
	if got[u1.ID] != "Already titled" || got[u2.ID] != "CSV table viewer" || got[u3.ID] != "Fix edit buttons" {
		t.Fatalf("unexpected persisted summaries: %+v", got)
	}
	if emitted[u2.ID] != "CSV table viewer" || emitted[u3.ID] != "Fix edit buttons" {
		t.Fatalf("unexpected emitted summary events: %+v", emitted)
	}
}

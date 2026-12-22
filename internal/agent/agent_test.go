package agent

import (
	"errors"
	"slices"
	"testing"
)

func TestResolveCLIModelAndEffortMatrix(t *testing.T) {
	r := NewRunner(nil)

	valid := []struct {
		model  string
		effort EffortLevel
		want   string
	}{
		{"neon", EffortLow, "gemini-4-neon-low"},
		{"neon", EffortMedium, "gemini-4-neon-medium"},
		{"neon", EffortHigh, "gemini-4-neon-high"},
		{"neon", EffortXHigh, "gemini-4-neon-xhigh"},
		{"hydrogen", EffortLow, "gemini-4-hydrogen-low"},
		{"hydrogen", EffortXHigh, "gemini-4-hydrogen-xhigh"},
		{"carbon", EffortLow, "gemini-4-carbon-low"},
		{"carbon", EffortMedium, "gemini-4-carbon-medium"},
		{"carbon", EffortHigh, "gemini-4-carbon-high"},
	}
	for _, tc := range valid {
		got, err := r.ResolveCLIModel("gemini", tc.model, tc.effort)
		if err != nil {
			t.Fatalf("ResolveCLIModel(%s, %s) unexpected err: %v", tc.model, tc.effort, err)
		}
		if got != tc.want {
			t.Fatalf("ResolveCLIModel(%s, %s) = %q, want %q", tc.model, tc.effort, got, tc.want)
		}
	}

	if got, err := r.ResolveCLIModel("claude", "opus", EffortMax); err != nil || got != "claude-opus-5-6" {
		t.Fatalf("ResolveCLIModel(claude, opus, max) = %q, err=%v", got, err)
	}
	if got, err := r.ResolveCLIModel("claude", "sonnet", EffortXHigh); err != nil || got != "claude-sonnet-5-6" {
		t.Fatalf("ResolveCLIModel(claude, sonnet, xhigh) = %q, err=%v", got, err)
	}

	if got, err := r.ResolveCLIModel("claude", "haiku", EffortLow); err != nil || got != "haiku" {
		t.Fatalf("ResolveCLIModel(claude, haiku, low) = %q, err=%v", got, err)
	}

	invalid := []struct {
		provider string
		model    string
		effort   EffortLevel
	}{
		{"gemini", "carbon", EffortXHigh},
		{"gemini", "carbon", EffortMax},
		{"gemini", "neon", EffortMax},
		{"gemini", "hydrogen", EffortMax},
		{"gemini", "unknown", EffortHigh},
		{"openai", "neon", EffortHigh},
	}
	for _, tc := range invalid {
		if got, err := r.ResolveCLIModel(tc.provider, tc.model, tc.effort); err == nil {
			t.Fatalf("ResolveCLIModel(%s, %s, %s) = %q, expected error", tc.provider, tc.model, tc.effort, got)
		}
	}
}

func TestParseStreamLineEvents(t *testing.T) {
	if _, ok := parseStreamLine("r1", "not json"); ok {
		t.Fatalf("expected non-json line to be ignored")
	}

	ev, ok := parseStreamLine("r1", `{"event":"init","conversation_id":"conv-1"}`)
	if !ok || ev.Kind != "init" || ev.ConversationID != "conv-1" {
		t.Fatalf("unexpected init event: %+v ok=%v", ev, ok)
	}

	ev, ok = parseStreamLine("r1", `{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"Hello "}}`)
	if !ok || ev.Kind != "text" || ev.Delta != "Hello " {
		t.Fatalf("unexpected text event: %+v ok=%v", ev, ok)
	}

	ev, ok = parseStreamLine("r1", `{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"ls -la"}}}}`)
	if !ok || ev.Kind != "tool_start" || ev.ToolName != "run_command" || ev.ToolSummary != "ls -la" {
		t.Fatalf("unexpected tool_start event: %+v ok=%v", ev, ok)
	}

	ev, ok = parseStreamLine("r1", `{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"run_command","duration_seconds":0.8,"tool_info":{"name":"run_command","output":"main.go\n"}}}`)
	if !ok || ev.Kind != "tool_done" || ev.ToolOutput != "main.go" || ev.DurationSeconds != 0.8 {
		t.Fatalf("unexpected tool_done event: %+v ok=%v", ev, ok)
	}

	ev, ok = parseStreamLine("r1", `{"event":"result","result":{"conversation_id":"conv-1","status":"SUCCESS","response":"Done","duration_seconds":2.1}}`)
	if !ok || ev.Kind != "done" || ev.Delta != "Done" || ev.DurationSeconds != 2.1 {
		t.Fatalf("unexpected done event: %+v ok=%v", ev, ok)
	}

	ev, ok = parseClaudeStreamLine("r2", `{"type":"assistant","session_id":"s1","message":{"content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"python app.py"}}]}}`)
	if !ok || ev.Kind != "tool_start" || ev.ToolName != "Bash" || ev.ToolSummary != "python app.py" {
		t.Fatalf("unexpected claude tool_start event: %+v ok=%v", ev, ok)
	}
	ev2, ok2 := parseClaudeStreamLine("r2", `{"type":"user","session_id":"s1","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"hello world\n"}]}}`)
	if !ok2 || ev2.Kind != "tool_done" || ev2.StepIndex != ev.StepIndex || ev2.ToolOutput != "hello world" {
		t.Fatalf("unexpected claude tool_done event: %+v ok=%v", ev2, ok2)
	}
}

func TestResolveCursorModels(t *testing.T) {
	r := &Runner{}
	cases := []struct {
		model  string
		effort EffortLevel
		want   string
	}{
		{"sonnet", EffortHigh, "claude-sonnet-5-5-high"},
		{"sonnet", EffortMax, "claude-sonnet-5-5-max"},
		{"opus", EffortXHigh, "claude-opus-5-5-xhigh"},
		{"sol", EffortLow, "gpt-6.2-sol-low"},
		{"astra", EffortHigh, "gpt-6.3-astra-high"},
		{"astra", EffortMax, "gpt-6.3-astra-max"},
		{"grok", EffortMedium, "grok-4.7-medium"},
		{"neon", EffortXHigh, "gemini-4-neon-xhigh"},
		{"auto", "", "auto"},
		{"auto", EffortHigh, "auto"}, // stale effort is ignored for effort-less models
	}
	for _, tc := range cases {
		got, err := r.ResolveCLIModel("cursor", tc.model, tc.effort)
		if err != nil || got != tc.want {
			t.Fatalf("ResolveCLIModel(cursor, %s, %s) = %q, err=%v, want %q", tc.model, tc.effort, got, err, tc.want)
		}
	}
	if got, err := r.ResolveCLIModel("cursor", "grok", EffortMax); err == nil {
		t.Fatalf("expected grok max to be rejected, got %q", got)
	}
	if got, err := r.ResolveCLIModel("cursor", "haiku", EffortHigh); err == nil {
		t.Fatalf("expected unknown cursor model to be rejected, got %q", got)
	}
	if r.modelSupportsEffort("cursor", "auto") || !r.modelSupportsEffort("cursor", "opus") {
		t.Fatalf("unexpected modelSupportsEffort results")
	}
}

func TestParseCursorStreamLine(t *testing.T) {
	if _, ok := parseCursorStreamLine("r", "not json"); ok {
		t.Fatalf("expected non-json line to be ignored")
	}

	ev, ok := parseCursorStreamLine("r", `{"type":"system","subtype":"init","session_id":"s1","model":"Auto"}`)
	if !ok || ev.Kind != "init" || ev.ConversationID != "s1" {
		t.Fatalf("unexpected init event: %+v ok=%v", ev, ok)
	}

	ev, ok = parseCursorStreamLine("r", `{"type":"thinking","subtype":"delta","text":"hmm","session_id":"s1","timestamp_ms":1}`)
	if !ok || ev.Kind != "thinking" || ev.Delta != "hmm" {
		t.Fatalf("unexpected thinking event: %+v ok=%v", ev, ok)
	}
	if _, ok := parseCursorStreamLine("r", `{"type":"thinking","subtype":"completed","session_id":"s1"}`); ok {
		t.Fatalf("expected thinking completion to be ignored")
	}

	ev, ok = parseCursorStreamLine("r", `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Hi"}]},"session_id":"s1","timestamp_ms":2}`)
	if !ok || ev.Kind != "text" || ev.Delta != "Hi" {
		t.Fatalf("unexpected text event: %+v ok=%v", ev, ok)
	}
	// The trailing full-text message has no timestamp_ms and must not be streamed twice.
	if _, ok := parseCursorStreamLine("r", `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Hi"}]},"session_id":"s1"}`); ok {
		t.Fatalf("expected duplicate assistant message to be ignored")
	}

	start, ok := parseCursorStreamLine("r", `{"type":"tool_call","subtype":"started","call_id":"c1","tool_call":{"shellToolCall":{"args":{"command":"ls"}}},"session_id":"s1"}`)
	if !ok || start.Kind != "tool_start" || start.ToolName != "shell" || start.ToolSummary != "ls" {
		t.Fatalf("unexpected tool_start event: %+v ok=%v", start, ok)
	}
	done, ok := parseCursorStreamLine("r", `{"type":"tool_call","subtype":"completed","call_id":"c1","tool_call":{"shellToolCall":{"args":{"command":"ls"},"result":{"success":{"stdout":"main.go\n"}}}},"session_id":"s1"}`)
	if !ok || done.Kind != "tool_done" || done.StepIndex != start.StepIndex || done.ToolOutput != "main.go" {
		t.Fatalf("unexpected tool_done event: %+v ok=%v", done, ok)
	}

	ev, ok = parseCursorStreamLine("r", `{"type":"result","subtype":"success","is_error":false,"duration_ms":2100,"result":"Done","session_id":"s1"}`)
	if !ok || ev.Kind != "done" || ev.Delta != "Done" || ev.DurationSeconds != 2.1 {
		t.Fatalf("unexpected done event: %+v ok=%v", ev, ok)
	}
	ev, ok = parseCursorStreamLine("r", `{"type":"result","subtype":"error","is_error":true,"result":"boom","session_id":"s1"}`)
	if !ok || ev.Kind != "error" || ev.Error != "boom" {
		t.Fatalf("unexpected error event: %+v ok=%v", ev, ok)
	}
}

func TestBuildClaudeArgs(t *testing.T) {
	const prompt = "Fix the booking rules.\nRun the tests."
	base := []string{
		"-p", prompt, "--model", "claude-opus-5-5", "--effort", "high",
		"--output-format", "stream-json", "--verbose", "--include-partial-messages",
		"--dangerously-skip-permissions",
	}
	mcp := []string{"--mcp-config", "mcp config.json", "--settings", "hooks.json"}
	sonnet := buildClaudeArgs(prompt, "claude-sonnet-5-6", EffortMedium, "", "", mcp, []string{"--resume", "child"})
	want := slices.Clone(base)
	want[3], want[5] = "claude-sonnet-5-6", "medium"
	want = append(want, mcp...)
	want = append(want, "--resume", "child", "--append-system-prompt", claudeCodingGuidance)
	if !slices.Equal(sonnet, want) {
		t.Fatalf("Sonnet medium: got %q, want %q", sonnet, want)
	}
	if slices.Contains(buildClaudeArgs(prompt, "claude-sonnet-5-6", EffortHigh, "", "", nil, nil), "--append-system-prompt") {
		t.Fatal("guidance unexpectedly applied to high effort")
	}
	for _, tc := range []struct {
		name, attachments, computer string
		mcp, session, want          []string
	}{
		{"fresh", "", "", nil, nil, nil},
		{"resume", "files", "FILES", mcp, claudeSessionArgs("child", "", ""),
			[]string{"--add-dir", "files", "--mcp-config", "mcp config.json", "--settings", "hooks.json", "--resume", "child"}},
		{"fork", "files", "screens", mcp, claudeSessionArgs("stale", "parent", "point"),
			[]string{"--add-dir", "files", "--add-dir", "screens", "--mcp-config", "mcp config.json", "--settings", "hooks.json",
				"--resume", "parent", "--fork-session", "--resume-session-at", "point"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := buildClaudeArgs(prompt, "claude-opus-5-5", EffortHigh, tc.attachments, tc.computer, tc.mcp, tc.session)
			if want := slices.Concat(base, tc.want); !slices.Equal(got, want) {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func TestClaudeSummarizedThinkingStream(t *testing.T) {
	var point string
	var events []StreamEvent
	for _, line := range []string{
		`{"type":"system","subtype":"init","session_id":"child"}`,
		`{"type":"stream_event","session_id":"child","event":{"type":"content_block_start","content_block":{"type":"thinking","thinking":""}}}`,
		`{"type":"stream_event","session_id":"child","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"Checking boundaries."}}}`,
		`{"type":"stream_event","session_id":"child","event":{"type":"content_block_delta","delta":{"type":"signature_delta","signature":"opaque"}}}`,
		`{"type":"assistant","session_id":"child","uuid":"a1","message":{"content":[{"type":"thinking","thinking":"Checking boundaries."}]}}`,
		`{"type":"assistant","session_id":"child","uuid":"a2","message":{"content":[{"type":"tool_use","id":"todo","name":"TodoWrite","input":{"todos":[{"content":"Test","status":"in_progress"}]}}]}}`,
		`{"type":"assistant","session_id":"child","uuid":"a3","message":{"content":[{"type":"tool_use","id":"tool","name":"Bash","input":{"command":"python -m pytest"}}]}}`,
		`{"type":"user","session_id":"child","message":{"content":[{"type":"tool_result","tool_use_id":"tool","content":"5 passed"}]}}`,
		`{"type":"stream_event","session_id":"child","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Fixed."}}}`,
		`{"type":"assistant","session_id":"child","uuid":"a4","message":{"content":[{"type":"text","text":"Fixed."}]}}`,
		`{"type":"result","subtype":"success","session_id":"child","result":"Fixed.","duration_ms":1250}`,
	} {
		got, ok := parseProviderStreamLines("claude", "r", line, &point)
		if !ok {
			t.Fatalf("unrecognized event %s", line)
		}
		events = append(events, got...)
	}
	var kinds []string
	for _, ev := range events {
		kinds = append(kinds, ev.Kind)
		if ev.ConversationID != "child" {
			t.Fatalf("wrong session: %+v", ev)
		}
	}
	want := []string{"init", "block_start", "thinking", "checklist", "tool_start", "tool_done", "text", "done"}
	if !slices.Equal(kinds, want) {
		t.Fatalf("got %v, want %v", kinds, want)
	}
	if events[2].Delta != "Checking boundaries." || events[3].Checklist.Items[0].Text != "Test" ||
		events[4].StepIndex != events[5].StepIndex || events[5].ToolOutput != "5 passed" ||
		events[6].Delta != "Fixed." || events[7].DurationSeconds != 1.25 || point != "a4" {
		t.Fatalf("unexpected stream: %+v, point %q", events, point)
	}
}

func TestClaudeBranchUsesFinalTopLevelAssistantUUID(t *testing.T) {
	var point string
	for _, line := range []string{
		`{"type":"assistant","uuid":"tool","message":{"content":[{"type":"tool_use"}]}}`,
		`{"type":"assistant","uuid":"reply","message":{"content":[{"type":"text","text":"Done"}]}}`,
		`{"type":"assistant","uuid":"nested","parent_tool_use_id":"tool","message":{"content":[]}}`,
		`{"type":"result","uuid":"result","result":"Done"}`,
	} {
		parseProviderStreamLines("claude", "run", line, &point)
	}
	want := []string{"--resume", "original", "--fork-session", "--resume-session-at", "reply"}
	if got := claudeSessionArgs("", "original", point); !slices.Equal(got, want) {
		t.Fatalf("wrong fork: %v", got)
	}
	if args := claudeSessionArgs("", "original", ""); len(args) != 0 {
		t.Fatalf("must not resume the source without an exact cutoff: %v", args)
	}
	if args := claudeSessionArgs("child", "", ""); !slices.Equal(args, []string{"--resume", "child"}) {
		t.Fatalf("subsequent turns should resume only the child: %v", args)
	}
}

func TestClaudeInterleavedTimelineAndParallelTools(t *testing.T) {
	lines := []string{
		`{"type":"stream_event","session_id":"s1","event":{"type":"content_block_start"}}`,
		`{"type":"stream_event","session_id":"s1","event":{"type":"content_block_delta","delta":{"text":"Checking files:"}}}`,
		`{"type":"stream_event","session_id":"s1","event":{"type":"content_block_start"}}`,
		`{"type":"assistant","session_id":"s1","message":{"content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"ls"}},{"type":"tool_use","id":"toolu_2","name":"Read","input":{"file_path":"main.go"}}]}}`,
		`{"type":"user","session_id":"s1","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"main.go"},{"type":"tool_result","tool_use_id":"toolu_2","content":"package main"}]}}`,
		`{"type":"stream_event","session_id":"s1","event":{"type":"content_block_start"}}`,
		`{"type":"stream_event","session_id":"s1","event":{"type":"content_block_delta","delta":{"text":"Now running tests:"}}}`,
		`{"type":"assistant","session_id":"s1","message":{"content":[{"type":"tool_use","id":"toolu_3","name":"Bash","input":{"command":"go test ./..."}}]}}`,
		`{"type":"user","session_id":"s1","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_3","content":"ok"}]}}`,
		`{"type":"stream_event","session_id":"s1","event":{"type":"content_block_start"}}`,
		`{"type":"stream_event","session_id":"s1","event":{"type":"content_block_delta","delta":{"text":"All green."}}}`,
	}

	tl := newTimeline()
	for _, line := range lines {
		events, _ := parseProviderStreamLines("claude", "r1", line, nil)
		for _, ev := range events {
			switch ev.Kind {
			case "block_start":
				tl.breakBlock()
			case "thinking", "text":
				tl.appendDelta(ev.Kind, ev.StepIndex, ev.Delta)
			case "tool_start":
				tl.upsertTool(ToolCall{
					StepIndex: ev.StepIndex,
					Name:      ev.ToolName,
					Summary:   ev.ToolSummary,
					Status:    "running",
				})
			case "tool_done":
				tl.upsertTool(ToolCall{
					StepIndex: ev.StepIndex,
					Output:    ev.ToolOutput,
					Status:    "done",
				})
			}
		}
	}

	got := tl.finish()
	wantKinds := []string{"text", "tool", "tool", "text", "tool", "text"}
	if len(got) != len(wantKinds) {
		t.Fatalf("got %d parts (%+v), want %d", len(got), got, len(wantKinds))
	}
	for i, wk := range wantKinds {
		if got[i].Kind != wk {
			t.Fatalf("part[%d].Kind = %q, want %q", i, got[i].Kind, wk)
		}
	}
	if got[0].Text != "Checking files:" || got[3].Text != "Now running tests:" || got[5].Text != "All green." {
		t.Fatalf("unexpected text parts: %q | %q | %q", got[0].Text, got[3].Text, got[5].Text)
	}
	if got[1].Tool.Output != "main.go" || got[2].Tool.Output != "package main" || got[4].Tool.Output != "ok" {
		t.Fatalf("unexpected tool outputs: %+v %+v %+v", got[1].Tool, got[2].Tool, got[4].Tool)
	}
}

func TestIgnoredStreamJSONNotTreatedAsRawAndAPIErrorExtracted(t *testing.T) {
	// Ignored valid stream-json envelopes must report isStreamJSON=true so they never
	// accumulate in rawLines and leak into error messages on non-zero exit.
	ignored := []struct {
		provider string
		line     string
	}{
		{"claude", `{"type":"system","subtype":"status","status":"requesting","session_id":"s1"}`},
		{"claude", `{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1"}},"session_id":"s1"}`},
		{"claude", `{"type":"system","subtype":"thinking_tokens","estimated_tokens":50,"session_id":"s1"}`},
		{"cursor", `{"type":"thinking","subtype":"completed","session_id":"s1"}`},
		{"gemini", `{"event":"step_update","step_update":{"step_index":1,"step_type":"agent_response"}}`},
	}
	for _, tc := range ignored {
		events, isJSON := parseProviderStreamLines(tc.provider, "r1", tc.line, nil)
		if len(events) != 0 || !isJSON {
			t.Fatalf("parseProviderStreamLines(%s) = (%+v, %v), want (nil, true)", tc.provider, events, isJSON)
		}
	}

	// Plain-text non-JSON lines must still report isStreamJSON=false.
	if events, isJSON := parseProviderStreamLines("claude", "r1", "fatal: authentication required", nil); len(events) != 0 || isJSON {
		t.Fatalf("expected plain text line to report isStreamJSON=false, got (%+v, %v)", events, isJSON)
	}

	// Claude synthetic assistant API error message (e.g. 5-hour usage limit) must produce a clean error event.
	rateLimitLine := `{"type":"assistant","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"You've hit your 5-hour limit · resets 3pm (Asia/Dubai)"}]},"session_id":"s1","error":"rate_limit","is_api_error_message":true}`
	events, isJSON := parseProviderStreamLines("claude", "r1", rateLimitLine, nil)
	if !isJSON || len(events) != 1 || events[0].Kind != "error" || events[0].Error != "You've hit your 5-hour limit · resets 3pm (Asia/Dubai)" {
		t.Fatalf("unexpected rate limit parse result: events=%+v isJSON=%v", events, isJSON)
	}

	// Gemini result with ERROR status must emit an error event.
	geminiErrLine := `{"event":"result","result":{"conversation_id":"c1","status":"ERROR","response":"quota exceeded"}}`
	events, isJSON = parseProviderStreamLines("gemini", "r1", geminiErrLine, nil)
	if !isJSON || len(events) != 1 || events[0].Kind != "error" || events[0].Error != "quota exceeded" {
		t.Fatalf("unexpected gemini error parse result: events=%+v isJSON=%v", events, isJSON)
	}
}

func TestResolveRunErrorPriority(t *testing.T) {
	if got := resolveRunError("You've hit your 5-hour limit", "stderr noise", []string{"raw"}, errors.New("scan"), errors.New("exit status 1")); got != "You've hit your 5-hour limit" {
		t.Fatalf("expected streamErr to win, got %q", got)
	}
	if got := resolveRunError("", "stderr failure", []string{"raw"}, nil, errors.New("exit status 1")); got != "stderr failure" {
		t.Fatalf("expected stderr to win, got %q", got)
	}
	if got := resolveRunError("", "", []string{"plain line 1", "plain line 2"}, nil, errors.New("exit status 1")); got != "plain line 1\nplain line 2" {
		t.Fatalf("expected rawLines to win, got %q", got)
	}
	if got := resolveRunError("", "", nil, errors.New("bufio.Scanner: token too long"), errors.New("exit status 1")); got != "bufio.Scanner: token too long" {
		t.Fatalf("expected scanErr to win, got %q", got)
	}
	if got := resolveRunError("", "", nil, nil, errors.New("exit status 1")); got != "exit status 1" {
		t.Fatalf("expected waitErr to win, got %q", got)
	}
	if got := resolveRunError("", "", nil, nil, nil); got != "Agent run failed" {
		t.Fatalf("expected fallback message, got %q", got)
	}
}

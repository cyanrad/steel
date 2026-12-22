package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"steel/internal/store"
)

// TestClaudeBenchmarkCLI is a subprocess helper for scripts/bench_claude.py.
// Only the benchmark requests live, quota-consuming, permission-bypassing calls.
func TestClaudeBenchmarkCLI(t *testing.T) {
	if os.Getenv("STEEL_CLAUDE_BENCH") != "1" {
		t.Skip("live benchmark only")
	}
	var req struct {
		Prompt, Model, Resume, Fork, At string
		Effort                          EffortLevel
		Flags                           []string
		Standalone                      bool
		Variant                         string
	}
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		t.Fatal(err)
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEEL_WORKDIR", dir)
	var mcp []string
	if !req.Standalone {
		mcp = benchmarkClaudeBridge(t, dir, req.Prompt, req.Variant == "legacy" || req.Variant == "bash")
	}
	session := claudeSessionArgs(req.Resume, req.Fork, req.At)
	args := buildClaudeArgs(req.Prompt, req.Model, req.Effort, "", "", mcp, session)
	if req.Variant != "steel" && args[len(args)-2] == "--append-system-prompt" {
		args = args[:len(args)-2]
	}
	bin, prefix, err := findProviderCommand("claude")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append(append(prefix, args...), req.Flags...)...)
	if req.Variant == "steel" || req.Variant == "http" {
		cmd.Env = claudeEnvironment(os.Environ())
	}
	cmd.WaitDelay = 2 * time.Second
	cmd.Stderr = os.Stderr
	configureChildProcess(cmd)
	start := time.Now()
	out, err := cmd.Output()
	elapsed := time.Since(start)
	// Check the real UI decoder and get Steel's exact inclusive fork point.
	var point string
	kinds := map[string]int{}
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		events, _ := parseProviderStreamLines("claude", "bench", string(line), &point)
		for _, ev := range events {
			kinds[ev.Kind]++
		}
	}
	fmt.Printf("%s\n", out)
	if err != nil {
		t.Fatal(err)
	}
	if kinds["done"] != 1 || kinds["error"] != 0 || point == "" {
		t.Fatalf("incomplete stream: %v", kinds)
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{
		"type": "steel_bench", "wall_s": elapsed.Seconds(), "point": point, "events": kinds,
	}); err != nil {
		t.Fatal(err)
	}
}

func benchmarkClaudeBridge(t *testing.T, dir, prompt string, legacy bool) []string {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "steel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	project, err := st.CreateProject(store.CreateProjectInput{Name: "Benchmark", Folder: dir})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := st.CreateChat(project.ID, "Benchmark", "claude", "sonnet", "medium")
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(st)
	id := newRunID()
	r.active[id] = activeRun{chatID: chat.ID, tools: toolsForPrompt("claude", prompt, false, false), tl: newTimeline()}
	r.coordinator.RegisterRun(id, chat.ID, "Benchmark", project.ID, dir, "claude", "Sonnet", nil)
	url := r.ensureBridge()
	if url == "" {
		t.Fatal("could not start Steel bridge")
	}
	t.Setenv("STEEL_HOME", st.DataDir())
	t.Setenv("STEEL_API_URL", url)
	t.Setenv("STEEL_MCP_URL", buildMCPEndpointURL(url, project.ID, id, chat.ID))
	t.Setenv("STEEL_PROJECT_ID", project.ID)
	t.Setenv("STEEL_RUN_ID", id)
	t.Setenv("STEEL_CHAT_ID", chat.ID)
	args, cleanup, err := prepareProviderMCP(st.DataDir(), "claude", url, project.ID, id, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	if legacy {
		// Recreate the old command hooks only in this throwaway benchmark.
		script, err := ensureHookScript(filepath.Dir(args[3]))
		if err != nil {
			t.Fatal(err)
		}
		hooks := map[string]any{}
		for event, phase := range map[string]string{"PreToolUse": "pre", "PostToolUse": "post", "PostToolUseFailure": "post-failure"} {
			timeout := 15
			if phase == "pre" {
				timeout = 70
			}
			hooks[event] = []map[string]any{{
				"matcher": "Edit|Write|MultiEdit|NotebookEdit|Bash",
				"hooks":   []map[string]any{{"type": "command", "command": hookCommand(script, phase, "claude"), "timeout": timeout}},
			}}
		}
		if err := writeJSONFileAtomic(args[3], map[string]any{"hooks": hooks}); err != nil {
			t.Fatal(err)
		}
	}
	return args
}

package agent

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const agySteelHookName = "steel-lock"

var (
	agyMCPMu        sync.Mutex
	agyActiveRuns   = map[string]struct{}{}
	agyComputerRuns = map[string]struct{}{}
	agyConfigPathFn = defaultAgyMCPConfigPath
	agyHooksPathFn  = defaultAgyHooksConfigPath

	codexHooksMu     sync.Mutex
	codexActiveRuns  = map[string]struct{}{}
	codexHooksPathFn = defaultCodexHooksConfigPath
)

func defaultCodexHooksConfigPath() (string, error) {
	dir := codexHomeDir()
	if dir == "" {
		return "", fmt.Errorf("resolve codex home dir")
	}
	return filepath.Join(dir, "hooks.json"), nil
}

func defaultAgyMCPConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini", "config", "mcp_config.json"), nil
}

func defaultAgyHooksConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini", "hooks.json"), nil
}

func buildMCPEndpointURL(bridgeURL, projectID, runID, chatID string) string {
	return buildMCPEndpointURLWithOptions(bridgeURL, "/mcp", projectID, runID, chatID, false)
}

func buildMCPEndpointURLWithOptions(bridgeURL, path, projectID, runID, chatID string, computerUse bool) string {
	base := strings.TrimRight(strings.TrimSpace(bridgeURL), "/") + path
	q := url.Values{}
	if projectID != "" {
		q.Set("projectId", projectID)
	}
	if runID != "" {
		q.Set("runId", runID)
	}
	if chatID != "" {
		q.Set("chatId", chatID)
	}
	if computerUse {
		q.Set("computerUse", "1")
	}
	if encoded := q.Encode(); encoded != "" {
		return base + "?" + encoded
	}
	return base
}

func buildMCPHeaders(projectID, runID, chatID string) map[string]string {
	return buildMCPHeadersWithOptions(projectID, runID, chatID, false)
}

func buildMCPHeadersWithOptions(projectID, runID, chatID string, computerUse bool) map[string]string {
	headers := map[string]string{}
	if projectID != "" {
		headers["X-Steel-Project"] = projectID
	}
	if runID != "" {
		headers["X-Steel-Run"] = runID
	}
	if chatID != "" {
		headers["X-Steel-Chat"] = chatID
	}
	if computerUse {
		headers["X-Steel-Computer-Use"] = "1"
	}
	return headers
}

// steelHookScriptSource is a zero-dependency Node.js CLI hook shim shared across Codex,
// Cursor, and Gemini (agy). It forwards PreToolUse/PostToolUse events to Steel's loopback
// bridge so mutating file edits and shell commands are guarded by hard cross-thread locks.
const steelHookScriptSource = `#!/usr/bin/env node
import http from "node:http";
import { URL } from "node:url";

const phase = (process.argv[2] || "pre").toLowerCase();
const provider = (process.argv[3] || "claude").toLowerCase();

function emit(obj) {
  process.stdout.write(JSON.stringify(obj));
}

function allowFallback() {
  if (phase === "post" || phase === "post-failure") {
    emit({});
    return;
  }
  if (provider === "cursor") {
    emit({ permission: "allow" });
    return;
  }
  if (provider === "gemini") {
    emit({ decision: "allow" });
    return;
  }
  emit({
    hookSpecificOutput: {
      hookEventName: "PreToolUse",
      permissionDecision: "allow",
    },
  });
}

function readStdin() {
  return new Promise((resolve) => {
    const chunks = [];
    process.stdin.on("data", (c) => chunks.push(c));
    process.stdin.on("end", () => resolve(Buffer.concat(chunks).toString("utf8")));
    process.stdin.on("error", () => resolve(""));
  });
}

function parseToolPayload(raw) {
  let obj = {};
  try {
    obj = raw && raw.trim() ? JSON.parse(raw) : {};
  } catch {
    obj = {};
  }
  // Agy / Gemini uses camelCase toolCall: { id, name, args }.
  if (obj.toolCall && typeof obj.toolCall === "object") {
    return {
      toolName: String(obj.toolCall.name || ""),
      toolCallId: String(obj.toolCall.id || ""),
      toolInput: obj.toolCall.args && typeof obj.toolCall.args === "object" ? obj.toolCall.args : {},
    };
  }
  // Claude & Cursor use tool_name / tool_use_id / tool_input (with occasional camelCase fallbacks).
  const toolName = String(obj.tool_name || obj.toolName || "");
  const toolCallId = String(obj.tool_use_id || obj.call_id || obj.toolCallId || "");
  let toolInput = obj.tool_input || obj.toolInput || {};
  if (typeof toolInput === "string") {
    try {
      toolInput = JSON.parse(toolInput);
    } catch {
      toolInput = /^(apply_patch|ApplyPatch)$/i.test(toolName) ? {patch: toolInput} : {};
    }
  }
  if (!toolInput || typeof toolInput !== "object") {
    toolInput = {};
  }
  // Cursor beforeShellExecution/file hooks may place command or file_path at top level.
  if (Object.keys(toolInput).length === 0) {
    for (const k of ["file_path", "path", "command", "CommandLine", "TargetFile"]) {
      if (typeof obj[k] === "string") {
        toolInput[k] = obj[k];
      }
    }
  }
  return { toolName, toolCallId, toolInput };
}

function postJSON(endpoint, headers, bodyObj, timeoutMs) {
  return new Promise((resolve, reject) => {
    const u = new URL(endpoint);
    const data = Buffer.from(JSON.stringify(bodyObj), "utf8");
    const req = http.request(
      {
        hostname: u.hostname,
        port: u.port,
        path: u.pathname + u.search,
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "Content-Length": String(data.length),
          ...headers,
        },
        timeout: timeoutMs,
      },
      (res) => {
        const chunks = [];
        res.on("data", (c) => chunks.push(c));
        res.on("end", () => {
          try {
            resolve(JSON.parse(Buffer.concat(chunks).toString("utf8")));
          } catch (err) {
            reject(err);
          }
        });
      },
    );
    req.on("timeout", () => {
      req.destroy(new Error("timeout"));
    });
    req.on("error", reject);
    req.write(data);
    req.end();
  });
}

function formatProviderOutput(res) {
  const denied = res && res.decision === "deny";
  const reason = res && typeof res.reason === "string" ? res.reason : "";
  const extra = res && typeof res.additionalContext === "string" ? res.additionalContext : "";

  if (phase === "post" || phase === "post-failure") {
    if (provider === "cursor") {
      emit(extra ? { additional_context: extra } : {});
      return;
    }
    if ((provider === "claude" || provider === "openai") && extra && phase === "post") {
      emit({
        hookSpecificOutput: {
          hookEventName: "PostToolUse",
          additionalContext: extra,
        },
      });
      return;
    }
    emit({});
    return;
  }

  if (provider === "cursor") {
    const out = { permission: denied ? "deny" : "allow" };
    if (denied && reason) {
      out.user_message = reason;
      out.agent_message = reason;
    } else if (extra) {
      out.agent_message = extra;
    }
    emit(out);
    return;
  }

  if (provider === "gemini") {
    const out = { decision: denied ? "deny" : "allow" };
    if (denied && reason) {
      out.reason = reason;
    }
    emit(out);
    return;
  }

  const hookSpecificOutput = {
    hookEventName: "PreToolUse",
    permissionDecision: denied ? "deny" : "allow",
  };
  if (denied && reason) {
    hookSpecificOutput.permissionDecisionReason = reason;
  }
  if (extra) {
    hookSpecificOutput.additionalContext = extra;
  }
  emit({ hookSpecificOutput });
}

async function main() {
  const apiUrl = (process.env.STEEL_API_URL || "").trim().replace(/\/+$/, "");
  if (!apiUrl) {
    allowFallback();
    return;
  }
  const raw = await readStdin();
  const { toolName, toolCallId, toolInput } = parseToolPayload(raw);
  if (!toolName) {
    allowFallback();
    return;
  }
  const isPost = phase === "post" || phase === "post-failure";
  const endpoint = apiUrl + (isPost ? "/hook/post-tool" : "/hook/pre-tool");
  const payload = {
    provider,
    event: isPost ? "post" : "pre",
    failed: phase === "post-failure",
    runId: (process.env.STEEL_RUN_ID || "").trim(),
    chatId: (process.env.STEEL_CHAT_ID || "").trim(),
    projectId: (process.env.STEEL_PROJECT_ID || "").trim(),
    toolName,
    toolCallId,
    toolInput,
  };
  const headers = {};
  if (payload.projectId) headers["X-Steel-Project"] = payload.projectId;
  if (payload.runId) headers["X-Steel-Run"] = payload.runId;
  if (payload.chatId) headers["X-Steel-Chat"] = payload.chatId;

  try {
    const res = await postJSON(endpoint, headers, payload, isPost ? 10000 : 60000);
    formatProviderOutput(res);
  } catch {
    allowFallback();
  }
}

main().catch(() => allowFallback());
`

func ensureHookScript(mcpDir string) (string, error) {
	if err := os.MkdirAll(mcpDir, 0o755); err != nil {
		return "", fmt.Errorf("create mcp dir: %w", err)
	}
	scriptPath := filepath.Join(mcpDir, "steel-hook.mjs")
	if existing, err := os.ReadFile(scriptPath); err == nil && string(existing) == steelHookScriptSource {
		return scriptPath, nil
	}
	tmp := scriptPath + "." + newRunID() + ".tmp"
	if err := os.WriteFile(tmp, []byte(steelHookScriptSource), 0o755); err != nil {
		return "", fmt.Errorf("write hook script: %w", err)
	}
	if err := os.Rename(tmp, scriptPath); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("install hook script: %w", err)
	}
	return scriptPath, nil
}

func hookCommand(scriptPath, phase, provider string) string {
	return fmt.Sprintf(`node "%s" %s %s`, filepath.ToSlash(scriptPath), phase, provider)
}

// prepareProviderMCP configures the native Steel MCP server and hard pre/post tool lock hooks
// for a single provider CLI run. It returns extra CLI flags and a cleanup callback.
func prepareProviderMCP(dataDir, providerID, bridgeURL, projectID, runID, chatID string) ([]string, func(), error) {
	return prepareProviderMCPWithComputer(dataDir, providerID, bridgeURL, projectID, runID, chatID, false)
}

func prepareProviderMCPWithComputer(dataDir, providerID, bridgeURL, projectID, runID, chatID string, computerUse bool) ([]string, func(), error) {
	if strings.TrimSpace(bridgeURL) == "" {
		return nil, func() {}, nil
	}
	mcpURL := buildMCPEndpointURLWithOptions(bridgeURL, "/mcp", projectID, runID, chatID, computerUse)
	headers := buildMCPHeadersWithOptions(projectID, runID, chatID, computerUse)

	baseDir := strings.TrimSpace(dataDir)
	if baseDir == "" {
		baseDir = os.TempDir()
	}
	mcpDir := filepath.Join(baseDir, "mcp")
	hookScriptPath := ""
	if providerID != "claude" {
		hookScriptPath, _ = ensureHookScript(mcpDir)
	}

	switch providerID {
	case "openai":
		extraArgs := []string{
			"-c", fmt.Sprintf("mcp_servers.%s.url=%s", mcpServerName, strconv.Quote(mcpURL)),
		}
		headerKeys := make([]string, 0, len(headers))
		for k := range headers {
			headerKeys = append(headerKeys, k)
		}
		sort.Strings(headerKeys)
		for _, k := range headerKeys {
			extraArgs = append(extraArgs, "-c", fmt.Sprintf("mcp_servers.%s.http_headers.%s=%s", mcpServerName, k, strconv.Quote(headers[k])))
		}
		if hookScriptPath != "" {
			_ = registerCodexHooks(runID, hookScriptPath)
		}
		return extraArgs, func() {
			unregisterCodexHooks(runID)
		}, nil

	case "claude":
		if err := os.MkdirAll(mcpDir, 0o755); err != nil {
			return nil, func() {}, fmt.Errorf("create mcp dir: %w", err)
		}
		cfgPath := filepath.Join(mcpDir, fmt.Sprintf("claude-%s.json", runID))
		payload := map[string]any{
			"mcpServers": map[string]any{
				mcpServerName: map[string]any{
					"type":    "http",
					"url":     mcpURL,
					"headers": headers,
				},
			},
		}
		if err := writeJSONFileAtomic(cfgPath, payload); err != nil {
			return nil, func() {}, err
		}

		settingsPath := filepath.Join(mcpDir, fmt.Sprintf("claude-settings-%s.json", runID))
		hooks := map[string]any{}
		for _, event := range []string{"PreToolUse", "PostToolUse", "PostToolUseFailure"} {
			hook := map[string]any{
				"type": "http", "url": strings.TrimRight(bridgeURL, "/") + "/hook/claude",
				"headers": headers, "timeout": 15,
			}
			if event == "PreToolUse" {
				hook["timeout"] = 70
				hook["onFailure"] = "block"
			}
			hooks[event] = []map[string]any{{
				"matcher": "Edit|Write|MultiEdit|NotebookEdit|Bash|PowerShell",
				"hooks":   []map[string]any{hook},
			}}
		}
		if err := writeJSONFileAtomic(settingsPath, map[string]any{"hooks": hooks}); err != nil {
			_ = os.Remove(cfgPath)
			return nil, func() {}, err
		}
		return []string{"--mcp-config", cfgPath, "--settings", settingsPath}, func() {
			_ = os.Remove(cfgPath)
			_ = os.Remove(settingsPath)
		}, nil

	case "cursor":
		// Nest the plugin inside a per-run parent directory so its basename is always "steel"
		// (Cursor derives its MCP namespace from the plugin directory basename: "plugin-<basename>-<server>").
		runRoot := filepath.Join(mcpDir, fmt.Sprintf("cursor-%s", runID))
		pluginDir := filepath.Join(runRoot, mcpServerName)
		metaDir := filepath.Join(pluginDir, ".cursor-plugin")
		if err := os.MkdirAll(metaDir, 0o755); err != nil {
			return nil, func() {}, fmt.Errorf("create cursor plugin dir: %w", err)
		}
		manifest := map[string]any{
			"name":        mcpServerName,
			"description": "Steel projects, tasks, and multi-thread coordination MCP server",
			"version":     mcpServerVersion,
			"mcpServers":  ".mcp.json",
		}
		if hookScriptPath != "" {
			hooksDir := filepath.Join(pluginDir, "hooks")
			if err := os.MkdirAll(hooksDir, 0o755); err == nil {
				hooksCfg := map[string]any{
					"version": 1,
					"hooks": map[string]any{
						"preToolUse": []map[string]any{
							{
								"command": hookCommand(hookScriptPath, "pre", "cursor"),
								"matcher": "Write|Edit|StrReplace|Delete|ApplyPatch|apply_patch|Shell",
								"timeout": 70,
							},
						},
						"postToolUse": []map[string]any{
							{
								"command": hookCommand(hookScriptPath, "post", "cursor"),
								"matcher": "Write|Edit|StrReplace|Delete|ApplyPatch|apply_patch|Shell",
								"timeout": 15,
							},
						},
						"postToolUseFailure": []map[string]any{
							{
								"command": hookCommand(hookScriptPath, "post-failure", "cursor"),
								"matcher": "Write|Edit|StrReplace|Delete|ApplyPatch|apply_patch|Shell",
								"timeout": 15,
							},
						},
					},
				}
				if err := writeJSONFileAtomic(filepath.Join(hooksDir, "hooks.json"), hooksCfg); err == nil {
					manifest["hooks"] = "hooks/hooks.json"
				}
			}
		}
		if err := writeJSONFileAtomic(filepath.Join(metaDir, "plugin.json"), manifest); err != nil {
			_ = os.RemoveAll(runRoot)
			return nil, func() {}, err
		}
		mcpCfg := map[string]any{
			"mcpServers": map[string]any{
				mcpServerName: map[string]any{
					"url":     mcpURL,
					"headers": headers,
				},
			},
		}
		if err := writeJSONFileAtomic(filepath.Join(pluginDir, ".mcp.json"), mcpCfg); err != nil {
			_ = os.RemoveAll(runRoot)
			return nil, func() {}, err
		}
		return []string{"--plugin-dir", pluginDir, "--approve-mcps"}, func() {
			_ = os.RemoveAll(runRoot)
		}, nil

	default:
		// Gemini / agy discovers HTTP MCP servers from ~/.gemini/config/mcp_config.json
		// and lifecycle hooks from ~/.gemini/hooks.json.
		// Keep Computer Use on a dedicated ref-counted server entry ("steel_computer") so normal
		// threads never see computer_use tools and concurrent runs do not clobber each other.
		stdURL := buildMCPEndpointURL(bridgeURL, projectID, runID, chatID)
		stdHeaders := buildMCPHeaders(projectID, runID, chatID)
		compURL := ""
		if computerUse {
			compURL = buildMCPEndpointURLWithOptions(bridgeURL, "/mcp/computer", projectID, runID, chatID, true)
		}
		if err := registerAgyMCPServer(runID, stdURL, stdHeaders, hookScriptPath, compURL, headers); err != nil {
			return nil, func() {}, err
		}
		return nil, func() {
			unregisterAgyMCPServer(runID)
		}, nil
	}
}

func registerAgyMCPServer(runID, mcpURL string, headers map[string]string, hookScriptPath, computerMCPURL string, computerHeaders map[string]string) error {
	agyMCPMu.Lock()
	defer agyMCPMu.Unlock()

	cfgPath, err := agyConfigPathFn()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return err
	}

	root := readJSONObject(cfgPath)
	servers, _ := root["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	servers[mcpServerName] = map[string]any{
		"disabled":  false,
		"serverUrl": mcpURL,
		"headers":   headers,
	}
	if computerMCPURL != "" {
		servers[mcpComputerServerName] = map[string]any{
			"disabled":  false,
			"serverUrl": computerMCPURL,
			"headers":   computerHeaders,
		}
	}
	root["mcpServers"] = servers

	if err := writeJSONFileAtomic(cfgPath, root); err != nil {
		return err
	}

	if hookScriptPath != "" {
		_ = registerAgyHooksLocked(hookScriptPath)
	}
	agyActiveRuns[runID] = struct{}{}
	if computerMCPURL != "" {
		agyComputerRuns[runID] = struct{}{}
	}
	return nil
}

func registerAgyHooksLocked(hookScriptPath string) error {
	hooksPath, err := agyHooksPathFn()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(hooksPath), 0o755); err != nil {
		return err
	}
	root := readJSONObject(hooksPath)
	root[agySteelHookName] = map[string]any{
		"PreToolUse": []map[string]any{
			{
				"matcher": "write_file|edit_file|write_to_file|replace_file_content|multi_replace_file_content|delete_file|run_command",
				"hooks": []map[string]any{
					{
						"type":    "command",
						"command": hookCommand(hookScriptPath, "pre", "gemini"),
						"timeout": 70,
					},
				},
			},
		},
		"PostToolUse": []map[string]any{
			{
				"matcher": "write_file|edit_file|write_to_file|replace_file_content|multi_replace_file_content|delete_file|run_command",
				"hooks": []map[string]any{
					{
						"type":    "command",
						"command": hookCommand(hookScriptPath, "post", "gemini"),
						"timeout": 15,
					},
				},
			},
		},
	}
	return writeJSONFileAtomic(hooksPath, root)
}

func unregisterAgyMCPServer(runID string) {
	agyMCPMu.Lock()
	defer agyMCPMu.Unlock()

	_, hadComputer := agyComputerRuns[runID]
	delete(agyComputerRuns, runID)
	delete(agyActiveRuns, runID)
	if hadComputer && len(agyComputerRuns) == 0 {
		removeAgyMCPServerKeyLocked(mcpComputerServerName)
	}
	if len(agyActiveRuns) > 0 {
		return
	}
	removeAgyMCPServerKeyLocked(mcpServerName)
	removeAgyMCPServerKeyLocked(mcpComputerServerName)
	removeAgyHooksLocked()
}

func cleanupAllAgyMCPServers() {
	agyMCPMu.Lock()
	defer agyMCPMu.Unlock()

	if len(agyActiveRuns) == 0 && len(agyComputerRuns) == 0 {
		return
	}
	clear(agyActiveRuns)
	clear(agyComputerRuns)
	removeAgyMCPServerKeyLocked(mcpServerName)
	removeAgyMCPServerKeyLocked(mcpComputerServerName)
	removeAgyHooksLocked()
}

func removeAgyMCPServerKeyLocked(serverKey string) {
	cfgPath, err := agyConfigPathFn()
	if err != nil {
		return
	}
	if _, err := os.Stat(cfgPath); err != nil {
		return
	}
	root := readJSONObject(cfgPath)
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok {
		return
	}
	if _, exists := servers[serverKey]; !exists {
		return
	}
	delete(servers, serverKey)
	root["mcpServers"] = servers
	_ = writeJSONFileAtomic(cfgPath, root)
}

func removeAgyHooksLocked() {
	hooksPath, err := agyHooksPathFn()
	if err != nil {
		return
	}
	if _, err := os.Stat(hooksPath); err != nil {
		return
	}
	root := readJSONObject(hooksPath)
	if _, exists := root[agySteelHookName]; !exists {
		return
	}
	delete(root, agySteelHookName)
	if len(root) == 0 {
		_ = os.Remove(hooksPath)
		return
	}
	_ = writeJSONFileAtomic(hooksPath, root)
}

const codexSteelHookMatcher = "Bash|Shell|exec_command|shell_command|apply_patch|FileSystemWrite|Write|Edit"

func registerCodexHooks(runID, hookScriptPath string) error {
	codexHooksMu.Lock()
	defer codexHooksMu.Unlock()

	hooksPath, err := codexHooksPathFn()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(hooksPath), 0o755); err != nil {
		return err
	}

	root := readJSONObject(hooksPath)
	hooksObj, _ := root["hooks"].(map[string]any)
	if hooksObj == nil {
		hooksObj = map[string]any{}
	}

	preEntries := filterOutSteelCodexHooks(hooksObj["PreToolUse"])
	preEntries = append(preEntries, map[string]any{
		"matcher": codexSteelHookMatcher,
		"hooks": []map[string]any{
			{
				"type":    "command",
				"command": hookCommand(hookScriptPath, "pre", "openai"),
				"timeout": 70,
			},
		},
	})
	hooksObj["PreToolUse"] = preEntries

	postEntries := filterOutSteelCodexHooks(hooksObj["PostToolUse"])
	postEntries = append(postEntries, map[string]any{
		"matcher": codexSteelHookMatcher,
		"hooks": []map[string]any{
			{
				"type":    "command",
				"command": hookCommand(hookScriptPath, "post", "openai"),
				"timeout": 15,
			},
		},
	})
	hooksObj["PostToolUse"] = postEntries

	root["hooks"] = hooksObj
	if err := writeJSONFileAtomic(hooksPath, root); err != nil {
		return err
	}
	codexActiveRuns[runID] = struct{}{}
	return nil
}

func unregisterCodexHooks(runID string) {
	codexHooksMu.Lock()
	defer codexHooksMu.Unlock()

	delete(codexActiveRuns, runID)
	if len(codexActiveRuns) > 0 {
		return
	}
	removeCodexHooksLocked()
}

func cleanupAllCodexHooks() {
	codexHooksMu.Lock()
	defer codexHooksMu.Unlock()

	if len(codexActiveRuns) == 0 {
		return
	}
	clear(codexActiveRuns)
	removeCodexHooksLocked()
}

func removeCodexHooksLocked() {
	hooksPath, err := codexHooksPathFn()
	if err != nil {
		return
	}
	if _, err := os.Stat(hooksPath); err != nil {
		return
	}
	root := readJSONObject(hooksPath)
	hooksObj, ok := root["hooks"].(map[string]any)
	if !ok {
		return
	}
	changed := false
	for _, eventName := range []string{"PreToolUse", "PostToolUse"} {
		raw, exists := hooksObj[eventName]
		if !exists {
			continue
		}
		orig, _ := raw.([]any)
		filtered := filterOutSteelCodexHooks(raw)
		if len(filtered) != len(orig) {
			changed = true
		}
		if len(filtered) == 0 {
			delete(hooksObj, eventName)
		} else {
			hooksObj[eventName] = filtered
		}
	}
	if !changed {
		return
	}
	if len(hooksObj) == 0 {
		delete(root, "hooks")
	} else {
		root["hooks"] = hooksObj
	}
	if len(root) == 0 {
		_ = os.Remove(hooksPath)
		return
	}
	_ = writeJSONFileAtomic(hooksPath, root)
}

func filterOutSteelCodexHooks(raw any) []any {
	arr, ok := raw.([]any)
	if !ok || len(arr) == 0 {
		return nil
	}
	out := make([]any, 0, len(arr))
	for _, entry := range arr {
		if isSteelCodexHookEntry(entry) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func isSteelCodexHookEntry(entry any) bool {
	m, ok := entry.(map[string]any)
	if !ok {
		return false
	}
	hooks, ok := m["hooks"].([]any)
	if !ok {
		return false
	}
	for _, h := range hooks {
		hm, ok := h.(map[string]any)
		if !ok {
			continue
		}
		if cmd, ok := hm["command"].(string); ok && strings.Contains(cmd, "steel-hook.mjs") {
			return true
		}
	}
	return false
}

func readJSONObject(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{}
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return map[string]any{}
	}
	return obj
}

func writeJSONFileAtomic(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

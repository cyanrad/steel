package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"steel/internal/store"
)

const (
	defaultFileLockWaitTimeout     = 5 * time.Second
	defaultShellBarrierWaitTimeout = 45 * time.Second
	maxRecentThreadFiles           = 20
	maxRecentThreadTools           = 12
)

// ThreadToolActivity captures one recent tool invocation inside a running agent thread.
type ThreadToolActivity struct {
	ToolName string `json:"toolName"`
	Summary  string `json:"summary,omitempty"`
	At       string `json:"at"`
}

// ActiveThreadSnapshot is a read-only summary of one active agent run for cross-thread coordination.
type ActiveThreadSnapshot struct {
	RunID         string               `json:"runId"`
	ChatID        string               `json:"chatId"`
	ChatTitle     string               `json:"chatTitle"`
	ProjectID     string               `json:"projectId"`
	WorkDir       string               `json:"workDir,omitempty"`
	ProviderID    string               `json:"providerId"`
	ModelName     string               `json:"modelName"`
	TicketIDs     []string             `json:"ticketIds,omitempty"`
	LockedFiles   []string             `json:"lockedFiles"`
	RecentFiles   []string             `json:"recentFiles"`
	RecentTools   []ThreadToolActivity `json:"recentTools,omitempty"`
	ShellBusy     bool                 `json:"shellBusy,omitempty"`
	StartedAt     string               `json:"startedAt"`
	IsCurrentCall bool                 `json:"isCurrent,omitempty"`
}

// FileLockStatus reports whether a file is currently locked by an active thread.
type FileLockStatus struct {
	Locked      bool   `json:"locked"`
	OwnerRunID  string `json:"ownerRunId,omitempty"`
	OwnerChatID string `json:"ownerChatId,omitempty"`
	OwnerTitle  string `json:"ownerTitle,omitempty"`
	AcquiredAt  string `json:"acquiredAt,omitempty"`
}

type registeredThread struct {
	runID         string
	chatID        string
	chatTitle     string
	projectID     string
	projectFolder string
	providerID    string
	modelName     string
	ticketIDs     []string
	startedAt     time.Time
	recentFiles   []string
	recentTools   []ThreadToolActivity
}

type fileLease struct {
	projectID   string
	filePath    string
	lockKey     string
	ownerRunID  string
	ownerChatID string
	acquiredAt  time.Time
}

type shellBarrierLease struct {
	ownerRunID       string
	ownerChatID      string
	callID           string
	command          string
	blocksFileWrites bool
	acquiredAt       time.Time
}

type recentFileTouch struct {
	filePath      string
	lastRunID     string
	lastChatID    string
	lastChatTitle string
	touchedAt     time.Time
}

type hookRequest struct {
	Provider   string         `json:"provider"`
	Event      string         `json:"event"` // "pre" | "post"
	Failed     bool           `json:"failed,omitempty"`
	RunID      string         `json:"runId"`
	ChatID     string         `json:"chatId"`
	ProjectID  string         `json:"projectId"`
	ToolName   string         `json:"toolName"`
	ToolCallID string         `json:"toolCallId"`
	ToolInput  map[string]any `json:"toolInput"`
}

type hookResponse struct {
	Decision          string   `json:"decision"` // "allow" | "deny"
	Reason            string   `json:"reason,omitempty"`
	AdditionalContext string   `json:"additionalContext,omitempty"`
	LockedFiles       []string `json:"lockedFiles,omitempty"`
}

// threadCoordinator enforces hard per-file write leases, serializes mutating shell commands
// per project, and exposes live sibling thread state to MCP tools and prompt prefixes.
type threadCoordinator struct {
	mu               sync.Mutex
	notifyCh         chan struct{}
	threads          map[string]*registeredThread  // runID -> thread
	fileLocks        map[string]*fileLease         // projectID + "\x00" + lockKey -> lease
	shellBarriers    map[string]*shellBarrierLease // projectID -> barrier
	recentTouches    map[string]recentFileTouch    // projectID + "\x00" + lockKey -> last touch
	fileWaitTimeout  time.Duration
	shellWaitTimeout time.Duration
}

func newThreadCoordinator() *threadCoordinator {
	return &threadCoordinator{
		notifyCh:         make(chan struct{}),
		threads:          make(map[string]*registeredThread),
		fileLocks:        make(map[string]*fileLease),
		shellBarriers:    make(map[string]*shellBarrierLease),
		recentTouches:    make(map[string]recentFileTouch),
		fileWaitTimeout:  defaultFileLockWaitTimeout,
		shellWaitTimeout: defaultShellBarrierWaitTimeout,
	}
}

func (c *threadCoordinator) broadcastLocked() {
	close(c.notifyCh)
	c.notifyCh = make(chan struct{})
}

func canonicalLockKey(normPath string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(normPath)
	}
	return normPath
}

// workspaceScopeKey partitions locks and shell barriers by working directory (worktree),
// so threads in separate git worktrees of the same project never block each other.
func workspaceScopeKey(projectID, workDir string) string {
	dir := strings.TrimSpace(workDir)
	if dir == "" {
		return projectID
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = filepath.Clean(abs)
	} else {
		dir = filepath.Clean(dir)
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != "" {
		dir = filepath.Clean(resolved)
	}
	if runtime.GOOS == "windows" {
		dir = strings.ToLower(dir)
	}
	return projectID + "\x00" + dir
}

func compositeLockKey(scope, normPath string) string {
	return scope + "\x00" + canonicalLockKey(normPath)
}

func (c *threadCoordinator) RegisterRun(runID, chatID, chatTitle, projectID, projectFolder, providerID, modelName string, ticketIDs []string) {
	if strings.TrimSpace(runID) == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	copiedTickets := make([]string, 0, len(ticketIDs))
	for _, id := range ticketIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			copiedTickets = append(copiedTickets, trimmed)
		}
	}
	c.threads[runID] = &registeredThread{
		runID:         runID,
		chatID:        strings.TrimSpace(chatID),
		chatTitle:     strings.TrimSpace(chatTitle),
		projectID:     strings.TrimSpace(projectID),
		projectFolder: strings.TrimSpace(projectFolder),
		providerID:    strings.TrimSpace(providerID),
		modelName:     strings.TrimSpace(modelName),
		ticketIDs:     copiedTickets,
		startedAt:     time.Now().UTC(),
	}
}

func (c *threadCoordinator) UpdateChatTitle(chatID, title string) {
	chatID = strings.TrimSpace(chatID)
	title = strings.TrimSpace(title)
	if chatID == "" || title == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, th := range c.threads {
		if th.chatID == chatID {
			th.chatTitle = title
		}
	}
}

func (c *threadCoordinator) RecordToolActivity(runID, toolName, summary string) {
	if strings.TrimSpace(runID) == "" || strings.TrimSpace(toolName) == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	th, ok := c.threads[runID]
	if !ok {
		return
	}
	entry := ThreadToolActivity{
		ToolName: strings.TrimSpace(toolName),
		Summary:  truncateSingleLine(summary, 120),
		At:       time.Now().UTC().Format(time.RFC3339),
	}
	th.recentTools = append(th.recentTools, entry)
	if len(th.recentTools) > maxRecentThreadTools {
		th.recentTools = th.recentTools[len(th.recentTools)-maxRecentThreadTools:]
	}
}

// UnregisterRun removes a finished/cancelled run and releases every file lock and shell barrier it held.
func (c *threadCoordinator) UnregisterRun(runID string) {
	if strings.TrimSpace(runID) == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	delete(c.threads, runID)
	released := false
	for k, lease := range c.fileLocks {
		if lease.ownerRunID == runID {
			delete(c.fileLocks, k)
			released = true
		}
	}
	for pid, barrier := range c.shellBarriers {
		if barrier.ownerRunID == runID {
			delete(c.shellBarriers, pid)
			released = true
		}
	}
	if released {
		c.broadcastLocked()
	}
}

// ReleaseFileLocks releases either a single file lock or all file locks currently owned by runID.
func (c *threadCoordinator) ReleaseFileLocks(runID, projectID, projectFolder, filePath string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	if strings.TrimSpace(runID) == "" {
		return nil
	}
	if th, ok := c.threads[runID]; ok {
		if projectID == "" {
			projectID = th.projectID
		}
		if th.projectFolder != "" {
			projectFolder = th.projectFolder
		}
	}

	scope := workspaceScopeKey(projectID, projectFolder)
	released := make([]string, 0)
	if strings.TrimSpace(filePath) != "" {
		norm := store.NormalizeFileContextPath(projectFolder, filePath)
		if norm == "" {
			return nil
		}
		k := compositeLockKey(scope, norm)
		if lease, ok := c.fileLocks[k]; ok && lease.ownerRunID == runID {
			delete(c.fileLocks, k)
			released = append(released, lease.filePath)
		}
	} else {
		for k, lease := range c.fileLocks {
			if lease.ownerRunID == runID {
				delete(c.fileLocks, k)
				released = append(released, lease.filePath)
			}
		}
	}

	sort.Strings(released)
	if len(released) > 0 {
		c.broadcastLocked()
	}
	return released
}

// ListActiveThreads returns snapshots of all active runs for projectID (or all projects if projectID is empty).
func (c *threadCoordinator) ListActiveThreads(projectID, currentRunID string) []ActiveThreadSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()

	out := make([]ActiveThreadSnapshot, 0, len(c.threads))
	for _, th := range c.threads {
		if projectID != "" && th.projectID != projectID {
			continue
		}
		out = append(out, c.snapshotLocked(th, currentRunID))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt != out[j].StartedAt {
			return out[i].StartedAt < out[j].StartedAt
		}
		return out[i].RunID < out[j].RunID
	})
	return out
}

// FindActiveThreadByChatOrRun returns the active thread snapshot matching chatID or runID, if currently running.
func (c *threadCoordinator) FindActiveThreadByChatOrRun(chatID, runID string) (ActiveThreadSnapshot, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if runID != "" {
		if th, ok := c.threads[runID]; ok {
			return c.snapshotLocked(th, ""), true
		}
	}
	if chatID != "" {
		for _, th := range c.threads {
			if th.chatID == chatID {
				return c.snapshotLocked(th, ""), true
			}
		}
	}
	return ActiveThreadSnapshot{}, false
}

// FileLockInfo returns the current lock status for a normalized project file path.
func (c *threadCoordinator) FileLockInfo(projectID, projectFolder, rawPath string) FileLockStatus {
	norm := store.NormalizeFileContextPath(projectFolder, rawPath)
	if projectID == "" || norm == "" {
		return FileLockStatus{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	scope := workspaceScopeKey(projectID, projectFolder)
	lease, ok := c.fileLocks[compositeLockKey(scope, norm)]
	if !ok {
		return FileLockStatus{}
	}
	title := ""
	if owner, exists := c.threads[lease.ownerRunID]; exists {
		title = owner.chatTitle
	}
	return FileLockStatus{
		Locked:      true,
		OwnerRunID:  lease.ownerRunID,
		OwnerChatID: lease.ownerChatID,
		OwnerTitle:  title,
		AcquiredAt:  lease.acquiredAt.Format(time.RFC3339),
	}
}

func (c *threadCoordinator) snapshotLocked(th *registeredThread, currentRunID string) ActiveThreadSnapshot {
	locked := make([]string, 0)
	for _, lease := range c.fileLocks {
		if lease.ownerRunID == th.runID {
			locked = append(locked, lease.filePath)
		}
	}
	sort.Strings(locked)

	recentFiles := append([]string(nil), th.recentFiles...)
	recentTools := append([]ThreadToolActivity(nil), th.recentTools...)
	ticketIDs := append([]string(nil), th.ticketIDs...)

	scope := workspaceScopeKey(th.projectID, th.projectFolder)
	shellBusy := false
	if b, ok := c.shellBarriers[scope]; ok && b.ownerRunID == th.runID {
		shellBusy = true
	}

	return ActiveThreadSnapshot{
		RunID:         th.runID,
		ChatID:        th.chatID,
		ChatTitle:     th.chatTitle,
		ProjectID:     th.projectID,
		WorkDir:       th.projectFolder,
		ProviderID:    th.providerID,
		ModelName:     th.modelName,
		TicketIDs:     ticketIDs,
		LockedFiles:   locked,
		RecentFiles:   recentFiles,
		RecentTools:   recentTools,
		ShellBusy:     shellBusy,
		StartedAt:     th.startedAt.Format(time.RFC3339),
		IsCurrentCall: currentRunID != "" && th.runID == currentRunID,
	}
}

// HandlePreTool enforces hard file write leases and mutating shell barriers before a tool executes.
func (c *threadCoordinator) HandlePreTool(ctx context.Context, req hookRequest, projectFolder string, st *store.Store) hookResponse {
	tool := strings.TrimSpace(req.ToolName)
	if tool == "" || strings.TrimSpace(req.ProjectID) == "" || strings.TrimSpace(req.RunID) == "" {
		return hookResponse{Decision: "allow"}
	}

	// Prefer the thread's registered workDir (which may be a git worktree) over the project's main folder.
	c.mu.Lock()
	if th, ok := c.threads[req.RunID]; ok {
		if th.projectFolder != "" {
			projectFolder = th.projectFolder
		}
		if req.ChatID == "" {
			req.ChatID = th.chatID
		}
	}
	c.mu.Unlock()

	scope := workspaceScopeKey(req.ProjectID, projectFolder)

	if isShellToolName(tool) {
		cmdStr := extractShellCommand(req.ToolInput)
		if isInPlaceShellFileEdit(cmdStr) && c.hasActiveSiblingInScope(scope, req.RunID) {
			return hookResponse{
				Decision: "deny",
				Reason:   "Do not edit source files via in-place shell commands (sed -i / perl -i) while sibling threads share this workspace — use your native Edit/Write/StrReplace file tool so Steel's per-file write locks and recent-touch tracking stay enforced.",
			}
		}
		mode := classifyShellCommand(cmdStr)
		if mode == shellModeReadOnly {
			return hookResponse{Decision: "allow"}
		}
		return c.acquireShellBarrier(ctx, scope, req.RunID, req.ChatID, req.ToolCallID, cmdStr, mode == shellModeWorkspaceMutating)
	}

	if !isMutatingFileToolName(tool) {
		return hookResponse{Decision: "allow"}
	}

	paths := extractTargetFilePaths(projectFolder, req.ToolInput)
	if len(paths) == 0 {
		return hookResponse{Decision: "allow"}
	}

	return c.acquireFileLeases(ctx, req.ProjectID, scope, req.RunID, req.ChatID, paths, st)
}

// HandlePostTool releases transient shell barriers and updates touch timestamps after a tool completes.
func (c *threadCoordinator) HandlePostTool(req hookRequest, projectFolder string) hookResponse {
	tool := strings.TrimSpace(req.ToolName)
	if strings.TrimSpace(req.ProjectID) == "" || strings.TrimSpace(req.RunID) == "" {
		return hookResponse{Decision: "allow"}
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	th := c.threads[req.RunID]
	if th != nil && th.projectFolder != "" {
		projectFolder = th.projectFolder
	}
	scope := workspaceScopeKey(req.ProjectID, projectFolder)

	if isShellToolName(tool) {
		if b, ok := c.shellBarriers[scope]; ok && b.ownerRunID == req.RunID {
			if req.ToolCallID == "" || b.callID == "" || b.callID == req.ToolCallID {
				delete(c.shellBarriers, scope)
				c.broadcastLocked()
			}
		}
		return hookResponse{Decision: "allow"}
	}

	if isMutatingFileToolName(tool) && !req.Failed {
		paths := extractTargetFilePaths(projectFolder, req.ToolInput)
		title := ""
		chatID := req.ChatID
		if th != nil {
			title = th.chatTitle
			if chatID == "" {
				chatID = th.chatID
			}
		}
		now := time.Now().UTC()
		for _, p := range paths {
			k := compositeLockKey(scope, p)
			if lease, locked := c.fileLocks[k]; locked && lease.ownerRunID != req.RunID {
				continue
			}
			c.recentTouches[k] = recentFileTouch{
				filePath:      p,
				lastRunID:     req.RunID,
				lastChatID:    chatID,
				lastChatTitle: title,
				touchedAt:     now,
			}
			if th != nil {
				prependUniqueBounded(&th.recentFiles, p, maxRecentThreadFiles)
			}
		}
	}

	return hookResponse{Decision: "allow"}
}

func (c *threadCoordinator) acquireFileLeases(ctx context.Context, projectID, scope, runID, chatID string, paths []string, st *store.Store) hookResponse {
	deadline := time.NewTimer(c.fileWaitTimeout)
	defer deadline.Stop()

	for {
		c.mu.Lock()
		var blocker *fileLease
		var blockerTitle string
		var shellBlocker *shellBarrierLease
		var shellBlockerTitle string

		// Wait if another run currently holds an exclusive workspace-mutating shell barrier in this worktree.
		// Routine build/test commands (e.g. go test, npm run build) serialize against other shell
		// commands without blocking sibling threads from editing their own locked files.
		if b, ok := c.shellBarriers[scope]; ok && b.ownerRunID != runID && b.blocksFileWrites {
			shellBlocker = b
			if owner, exists := c.threads[b.ownerRunID]; exists {
				shellBlockerTitle = owner.chatTitle
			}
		}

		// Check if any requested file is locked by another run in the same worktree scope.
		if shellBlocker == nil {
			for _, p := range paths {
				if lease, ok := c.fileLocks[compositeLockKey(scope, p)]; ok && lease.ownerRunID != runID {
					blocker = lease
					if owner, exists := c.threads[lease.ownerRunID]; exists {
						blockerTitle = owner.chatTitle
					}
					break
				}
			}
		}

		if shellBlocker == nil && blocker == nil {
			now := time.Now().UTC()
			th := c.threads[runID]
			notices := make([]string, 0)
			for _, p := range paths {
				k := compositeLockKey(scope, p)
				if _, exists := c.fileLocks[k]; !exists {
					c.fileLocks[k] = &fileLease{
						projectID:   projectID,
						filePath:    p,
						lockKey:     canonicalLockKey(p),
						ownerRunID:  runID,
						ownerChatID: chatID,
						acquiredAt:  now,
					}
				}
				if th != nil {
					prependUniqueBounded(&th.recentFiles, p, maxRecentThreadFiles)
				}
				// Surface a heads-up if a sibling thread modified this file recently.
				if touch, ok := c.recentTouches[k]; ok && touch.lastRunID != runID && time.Since(touch.touchedAt) < 15*time.Minute {
					who := touch.lastChatID
					if touch.lastChatTitle != "" {
						who = fmt.Sprintf("%q (chat_id=%s)", touch.lastChatTitle, touch.lastChatID)
					}
					notices = append(notices, fmt.Sprintf("Sibling thread %s recently modified %s (%s ago).", who, p, time.Since(touch.touchedAt).Round(time.Second)))
				}
			}
			c.mu.Unlock()

			// Include latest 1-line file decisions when a sibling touched the file recently.
			if len(notices) > 0 && st != nil {
				for _, p := range paths {
					if page, err := st.ListFileContext(projectID, p, 3, 0); err == nil && len(page.Entries) > 0 {
						lines := make([]string, 0, len(page.Entries))
						for _, e := range page.Entries {
							lines = append(lines, "- "+e.Decision)
						}
						notices = append(notices, fmt.Sprintf("Recent file decisions for %s:\n%s", p, strings.Join(lines, "\n")))
					}
				}
			}
			return hookResponse{
				Decision:          "allow",
				AdditionalContext: strings.Join(notices, "\n"),
				LockedFiles:       paths,
			}
		}

		waitCh := c.notifyCh
		c.mu.Unlock()

		select {
		case <-waitCh:
			continue
		case <-ctx.Done():
			return hookResponse{
				Decision: "deny",
				Reason:   "Tool call cancelled while waiting for Steel file lock.",
			}
		case <-deadline.C:
			if shellBlocker != nil {
				who := shellBlocker.ownerChatID
				if shellBlockerTitle != "" {
					who = fmt.Sprintf("%q (chat_id=%s)", shellBlockerTitle, shellBlocker.ownerChatID)
				}
				return hookResponse{
					Decision: "deny",
					Reason: fmt.Sprintf(
						"Hard lock conflict: sibling thread %s is currently running a mutating shell command (%s) in this project. Retry shortly or call list_active_threads / get_thread_context(chat_id=%q).",
						who, truncateSingleLine(shellBlocker.command, 80), shellBlocker.ownerChatID,
					),
				}
			}
			who := blocker.ownerChatID
			if blockerTitle != "" {
				who = fmt.Sprintf("%q (chat_id=%s)", blockerTitle, blocker.ownerChatID)
			}
			return hookResponse{
				Decision: "deny",
				Reason: fmt.Sprintf(
					"Hard file lock conflict: %s is locked by active sibling thread %s. Call get_thread_context(chat_id=%q) or get_file_context(file_path=%q) to inspect their changes, work on non-overlapping files first, or retry once that thread finishes or calls release_file_lock.",
					blocker.filePath, who, blocker.ownerChatID, blocker.filePath,
				),
			}
		}
	}
}

func (c *threadCoordinator) hasActiveSiblingInScope(scope, runID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, th := range c.threads {
		if id != runID && workspaceScopeKey(th.projectID, th.projectFolder) == scope {
			return true
		}
	}
	return false
}

func (c *threadCoordinator) acquireShellBarrier(ctx context.Context, scope, runID, chatID, callID, command string, blocksFileWrites bool) hookResponse {
	deadline := time.NewTimer(c.shellWaitTimeout)
	defer deadline.Stop()

	for {
		c.mu.Lock()
		var blocker *shellBarrierLease
		var blockerTitle string
		if b, ok := c.shellBarriers[scope]; ok && b.ownerRunID != runID {
			blocker = b
			if owner, exists := c.threads[b.ownerRunID]; exists {
				blockerTitle = owner.chatTitle
			}
		}

		if blocker == nil {
			c.shellBarriers[scope] = &shellBarrierLease{
				ownerRunID:       runID,
				ownerChatID:      chatID,
				callID:           callID,
				command:          command,
				blocksFileWrites: blocksFileWrites,
				acquiredAt:       time.Now().UTC(),
			}
			c.mu.Unlock()
			return hookResponse{Decision: "allow"}
		}

		waitCh := c.notifyCh
		c.mu.Unlock()

		select {
		case <-waitCh:
			continue
		case <-ctx.Done():
			return hookResponse{
				Decision: "deny",
				Reason:   "Shell command cancelled while waiting for Steel project shell barrier.",
			}
		case <-deadline.C:
			who := blocker.ownerChatID
			if blockerTitle != "" {
				who = fmt.Sprintf("%q (chat_id=%s)", blockerTitle, blocker.ownerChatID)
			}
			return hookResponse{
				Decision: "deny",
				Reason: fmt.Sprintf(
					"Hard shell lock timeout: sibling thread %s is still running %q in this project. Call list_active_threads or retry once their command finishes.",
					who, truncateSingleLine(blocker.command, 80),
				),
			}
		}
	}
}

// Claude HTTP hooks deliver the same tool events as command hooks, without
// starting a shell and Node process for each pre/post notification.
func (r *Runner) handleClaudeHook(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var event struct {
		Name  string         `json:"hook_event_name"`
		Tool  string         `json:"tool_name"`
		ID    string         `json:"tool_use_id"`
		Input map[string]any `json:"tool_input"`
	}
	if err := json.NewDecoder(req.Body).Decode(&event); err != nil || event.Tool == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid Claude hook")
		return
	}
	payload := r.enrichHookRequest(req, hookRequest{
		Provider: "claude", ToolName: event.Tool, ToolCallID: event.ID, ToolInput: event.Input,
	})
	if payload.RunID == "" || payload.ProjectID == "" {
		writeJSONError(w, http.StatusBadRequest, "missing Claude hook context")
		return
	}
	folder := r.projectFolderFor(payload.ProjectID)
	switch event.Name {
	case "PreToolUse":
		payload.Event = "pre"
		res := r.coordinator.HandlePreTool(req.Context(), payload, folder, r.store)
		output := map[string]string{"hookEventName": event.Name, "permissionDecision": res.Decision}
		if res.Reason != "" {
			output["permissionDecisionReason"] = res.Reason
		}
		if res.AdditionalContext != "" {
			output["additionalContext"] = res.AdditionalContext
		}
		writeJSON(w, http.StatusOK, map[string]any{"hookSpecificOutput": output})
	case "PostToolUse", "PostToolUseFailure":
		payload.Event = "post"
		payload.Failed = event.Name == "PostToolUseFailure"
		r.coordinator.HandlePostTool(payload, folder)
		if !payload.Failed && isMutatingFileToolName(payload.ToolName) {
			r.noteDiagramEdit(payload.ProjectID, payload.RunID, payload.ToolInput)
		}
		writeJSON(w, http.StatusOK, struct{}{})
	default:
		writeJSONError(w, http.StatusBadRequest, "unknown Claude hook")
	}
}

func (r *Runner) handleHookPreTool(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var payload hookRequest
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		writeJSON(w, http.StatusOK, hookResponse{Decision: "allow"})
		return
	}
	payload = r.enrichHookRequest(req, payload)
	projectFolder := r.projectFolderFor(payload.ProjectID)
	res := r.coordinator.HandlePreTool(req.Context(), payload, projectFolder, r.store)
	writeJSON(w, http.StatusOK, res)
}

func (r *Runner) handleHookPostTool(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var payload hookRequest
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		writeJSON(w, http.StatusOK, hookResponse{Decision: "allow"})
		return
	}
	payload = r.enrichHookRequest(req, payload)
	projectFolder := r.projectFolderFor(payload.ProjectID)
	res := r.coordinator.HandlePostTool(payload, projectFolder)
	if !payload.Failed && isMutatingFileToolName(payload.ToolName) {
		r.noteDiagramEdit(payload.ProjectID, payload.RunID, payload.ToolInput)
	}
	writeJSON(w, http.StatusOK, res)
}

func (r *Runner) enrichHookRequest(req *http.Request, payload hookRequest) hookRequest {
	if payload.ProjectID == "" {
		payload.ProjectID = strings.TrimSpace(req.Header.Get("X-Steel-Project"))
	}
	if payload.RunID == "" {
		payload.RunID = strings.TrimSpace(req.Header.Get("X-Steel-Run"))
	}
	if payload.ChatID == "" {
		payload.ChatID = strings.TrimSpace(req.Header.Get("X-Steel-Chat"))
	}
	if payload.ChatID == "" && payload.RunID != "" {
		payload.ChatID = r.chatIDForRun(payload.RunID)
	}
	return payload
}

func (r *Runner) projectFolderFor(projectID string) string {
	if r.store == nil || strings.TrimSpace(projectID) == "" {
		return ""
	}
	p, err := r.store.GetProject(strings.TrimSpace(projectID))
	if err != nil {
		return ""
	}
	return p.Folder
}

func isMutatingFileToolName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "write", "edit", "strreplace", "str_replace", "multiedit", "multi_edit",
		"notebookedit", "notebook_edit", "delete", "delete_file",
		"write_file", "edit_file", "write_to_file",
		"replace_file_content", "multi_replace_file_content",
		"apply_patch", "applypatch", "patch_file",
		"filesystemwrite", "file_change":
		return true
	default:
		return false
	}
}

func isShellToolName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "shell", "bash", "powershell", "run_command", "terminal", "execute_command",
		"exec_command", "shell_command", "command_execution":
		return true
	default:
		return false
	}
}

func extractShellCommand(input map[string]any) string {
	for _, k := range []string{"command", "CommandLine", "cmd", "script"} {
		if s, ok := input[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// isReadOnlyShellCommand returns true only for unambiguously read-only inspection commands.
// Anything containing redirection, destructive flags, or build/test execution returns false
// so it acquires a per-workspace shell barrier.
func isReadOnlyShellCommand(cmd string) bool {
	return classifyShellCommand(cmd) == shellModeReadOnly
}

func extractTargetFilePaths(projectFolder string, input map[string]any) []string {
	if len(input) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, 2)
	add := func(raw string) {
		norm := store.NormalizeFileContextPath(projectFolder, raw)
		if norm == "" {
			return
		}
		key := canonicalLockKey(norm)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, norm)
	}

	for _, key := range []string{
		"file_path", "path", "TargetFile", "target_file", "notebook_path",
		"filepath", "file", "source", "destination", "old_path", "new_path",
	} {
		if s, ok := input[key].(string); ok {
			add(s)
		}
	}
	for _, listKey := range []string{"paths", "files"} {
		if arr, ok := input[listKey].([]any); ok {
			for _, item := range arr {
				if s, ok := item.(string); ok {
					add(s)
				}
			}
		}
	}
	for _, key := range []string{"patch", "input", "patchText"} {
		if patch, ok := input[key].(string); ok {
			for _, line := range strings.Split(patch, "\n") {
				for _, prefix := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "} {
					if file, found := strings.CutPrefix(line, prefix); found {
						add(file)
					}
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

func prependUniqueBounded(slice *[]string, item string, maxLen int) {
	if item == "" {
		return
	}
	key := canonicalLockKey(item)
	filtered := make([]string, 0, len(*slice)+1)
	filtered = append(filtered, item)
	for _, existing := range *slice {
		if canonicalLockKey(existing) == key {
			continue
		}
		filtered = append(filtered, existing)
		if len(filtered) >= maxLen {
			break
		}
	}
	*slice = filtered
}

func truncateSingleLine(s string, maxRunes int) string {
	clean := strings.Join(strings.Fields(s), " ")
	runes := []rune(clean)
	if len(runes) <= maxRunes {
		return clean
	}
	return string(runes[:maxRunes-1]) + "…"
}

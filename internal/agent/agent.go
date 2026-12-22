package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"steel/internal/computer"
	"steel/internal/store"
)

// StreamEventName is the Wails event channel used to stream real-time agent output to the UI.
const StreamEventName = "agent:stream"

// interruptedRunError marks an assistant reply whose run never reported completion; it is cleared when the run ends.
const interruptedRunError = "Interrupted: the app closed before this run finished"

// checkpointInterval throttles how often streamed text and thinking deltas are written to the database.
const checkpointInterval = 750 * time.Millisecond

// EffortLevel matches the reasoning effort levels supported across providers.
type EffortLevel string

const (
	EffortLow    EffortLevel = "low"
	EffortMedium EffortLevel = "medium"
	EffortHigh   EffortLevel = "high"
	EffortXHigh  EffortLevel = "xhigh"
	EffortMax    EffortLevel = "max"
	EffortUltra  EffortLevel = "ultra"
)

// ModelOption describes one selectable model and the effort levels it supports.
type ModelOption struct {
	ID            string        `json:"id"`
	Name          string        `json:"name"`
	Efforts       []EffortLevel `json:"efforts"`
	DefaultEffort EffortLevel   `json:"defaultEffort"`
}

// ProviderOption describes a CLI agent provider and its available models.
type ProviderOption struct {
	ID                      string        `json:"id"`
	Name                    string        `json:"name"`
	Models                  []ModelOption `json:"models"`
	SupportsImageGeneration bool          `json:"supportsImageGeneration,omitempty"`
}

// StartedRun identifies a newly launched streaming turn and its persisted chat session.
type StartedRun struct {
	RunID              string `json:"runId"`
	ChatID             string `json:"chatId"`
	UserMessageID      string `json:"userMessageId"`
	AssistantMessageID string `json:"assistantMessageId"`
}

// StreamEvent represents one incremental update emitted while an agent CLI turn is running.
type StreamEvent struct {
	RunID           string          `json:"runId"`
	ProjectID       string          `json:"projectId,omitempty"`
	ChatID          string          `json:"chatId,omitempty"`
	Kind            string          `json:"kind"` // init | thinking | text | tool_start | tool_done | checklist | question_request | question_resolved | approval_request | approval_resolved | tickets_changed | projects_changed | pages_changed | git_comments_changed | chat_renamed | done | error
	StepIndex       int             `json:"stepIndex,omitempty"`
	PartID          string          `json:"partId,omitempty"` // message part a thinking/text/tool/checklist/question event belongs to
	ConversationID  string          `json:"conversationId,omitempty"`
	Delta           string          `json:"delta,omitempty"`
	ToolName        string          `json:"toolName,omitempty"`
	ToolSummary     string          `json:"toolSummary,omitempty"`
	ToolOutput      string          `json:"toolOutput,omitempty"`
	DurationSeconds float64         `json:"durationSeconds,omitempty"`
	OutputFile      string          `json:"outputFile,omitempty"`
	Error           string          `json:"error,omitempty"`
	ApprovalID      string          `json:"approvalId,omitempty"`
	Action          string          `json:"action,omitempty"` // "move" | "delete" | "tool"
	TicketID        string          `json:"ticketId,omitempty"`
	TicketTitle     string          `json:"ticketTitle,omitempty"`
	TargetStatus    string          `json:"targetStatus,omitempty"`
	Tool            string          `json:"tool,omitempty"`     // tool approvals: "computer" | "image"
	Reason          string          `json:"reason,omitempty"`   // tool approvals: why the agent needs it
	Approved        bool            `json:"approved,omitempty"` // approval_resolved: the user accepted
	Checklist       *ChecklistBlock `json:"checklist,omitempty"`
	Question        *QuestionBlock  `json:"question,omitempty"`

	Images []store.ChatAttachment `json:"images,omitempty"` // image_generation: empty while waiting, then saved previews
}

type activeRun struct {
	cancel     context.CancelFunc
	pid        int
	chatID     string
	tools      runTools
	tl         *timeline
	checkpoint func(force bool)
	diagram    *diagramWatch
}

// Runner executes agent CLI commands inside project folders and streams events to the UI.
type Runner struct {
	store *store.Store
	emit  func(StreamEvent)

	mu     sync.Mutex
	active map[string]activeRun

	questionsMu sync.Mutex
	questions   map[string]*pendingQuestion

	coordinator *threadCoordinator
	computer    *computer.Manager

	bridgeOnce sync.Once
	bridgeURL  string

	usageMu       sync.Mutex
	usageCache    map[string]cachedUsage
	usageInFlight map[string]*usageFlight
	usageFetcher  func(providerID string) ProviderUsage

	titleCtx     context.Context
	cancelTitles context.CancelFunc

	extMu       sync.Mutex
	extCache    map[string]cachedExtensions
	extInFlight map[string]*extensionsFlight
	extFetcher  func(providerID string) ProviderExtensions
}

func NewRunner(st *store.Store) *Runner {
	titleCtx, cancelTitles := context.WithCancel(context.Background())
	r := &Runner{
		titleCtx:     titleCtx,
		cancelTitles: cancelTitles,
		store:        st,
		active:       make(map[string]activeRun),
		questions:    make(map[string]*pendingQuestion),
		coordinator:  newThreadCoordinator(),
	}
	r.computer = computer.NewManager(func(snap computer.StatusSnapshot) {
		state := "idle"
		if snap.Active {
			state = "active"
		}
		r.send(StreamEvent{
			RunID:  snap.RunID,
			ChatID: snap.ChatID,
			Kind:   "computer_use_status",
			Action: state,
			Delta:  snap.Action,
		})
	})
	return r
}

// GetComputerUseStatus reports whether any active agent run currently holds Computer Use control.
func (r *Runner) GetComputerUseStatus() computer.StatusSnapshot {
	if r.computer == nil {
		return computer.StatusSnapshot{}
	}
	return r.computer.Status()
}

// StopComputerUse immediately cancels every active Computer Use run and hides the on-screen overlay.
func (r *Runner) StopComputerUse() {
	if r.computer != nil {
		r.computer.StopAll()
	}
}

// BindEmitter registers the callback that forwards StreamEvents without exposing a func method to Wails bindings.
func BindEmitter(r *Runner, fn func(StreamEvent)) {
	r.mu.Lock()
	r.emit = fn
	r.mu.Unlock()
}

func (r *Runner) send(ev StreamEvent) {
	r.mu.Lock()
	fn := r.emit
	r.mu.Unlock()
	if fn != nil {
		fn(ev)
	}
}

// ListProviders returns the configured agent providers, models, and verified effort levels.
func (r *Runner) ListProviders() []ProviderOption {
	providers := []ProviderOption{
		{
			ID:   "gemini",
			Name: "Gemini",
			Models: []ModelOption{
				{
					ID:            "neon",
					Name:          "Neon",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh, EffortXHigh},
					DefaultEffort: EffortHigh,
				},
				{
					ID:            "hydrogen",
					Name:          "Hydrogen",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh, EffortXHigh},
					DefaultEffort: EffortHigh,
				},
				{
					ID:            "carbon",
					Name:          "Carbon",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh},
					DefaultEffort: EffortHigh,
				},
			},
		},
		{
			ID:   "claude",
			Name: "Claude",
			Models: []ModelOption{
				{
					ID:            "opus",
					Name:          "Opus",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax},
					DefaultEffort: EffortHigh,
				},
				{
					ID:            "sonnet",
					Name:          "Sonnet",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh, EffortXHigh},
					DefaultEffort: EffortHigh,
				},
				{
					ID:            "haiku",
					Name:          "Haiku",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh},
					DefaultEffort: EffortHigh,
				},
			},
		},
		{
			ID:   "cursor",
			Name: "Cursor",
			Models: []ModelOption{
				{
					ID:            "sonnet",
					Name:          "Sonnet",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax},
					DefaultEffort: EffortHigh,
				},
				{
					ID:            "opus",
					Name:          "Opus",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax},
					DefaultEffort: EffortHigh,
				},
				{
					ID:            "sol",
					Name:          "Sol",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax},
					DefaultEffort: EffortHigh,
				},
				{
					ID:            "astra",
					Name:          "Astra",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax},
					DefaultEffort: EffortHigh,
				},
				{
					ID:            "grok",
					Name:          "Grok",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh, EffortXHigh},
					DefaultEffort: EffortHigh,
				},
				{
					ID:            "neon",
					Name:          "Neon",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh, EffortXHigh},
					DefaultEffort: EffortHigh,
				},
				{
					// Auto lets Cursor pick the model, so it exposes no effort levels.
					ID:      "auto",
					Name:    "Auto",
					Efforts: []EffortLevel{},
				},
			},
		},
		{
			ID:   "openai",
			Name: "OpenAI",
			Models: []ModelOption{
				{
					ID:            "gpt-6.3-astra",
					Name:          "GPT-6.3 Astra",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax, EffortUltra},
					DefaultEffort: EffortHigh,
				},
				{
					ID:            "gpt-6.2-sol",
					Name:          "GPT-6.2 Sol",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax, EffortUltra},
					DefaultEffort: EffortHigh,
				},
				{
					ID:            "gpt-6.2-astra",
					Name:          "GPT-6.2 Astra",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax, EffortUltra},
					DefaultEffort: EffortHigh,
				},
				{
					ID:            "gpt-6.1-terra",
					Name:          "GPT-6.1 Terra",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax, EffortUltra},
					DefaultEffort: EffortHigh,
				},
				{
					ID:            "gpt-6-luna",
					Name:          "GPT-6 Luna",
					Efforts:       []EffortLevel{EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax},
					DefaultEffort: EffortHigh,
				},
			},
		},
	}
	for i := range providers {
		providers[i].SupportsImageGeneration = nativeImageTools[providers[i].ID] != ""
	}
	return providers
}

var quotedTicketRE = regexp.MustCompile(`@"[^"\r\n]+"`)

// A ticket title is data, not a request to activate tools named in it.
func matchesPromptCommand(prompt string, command *regexp.Regexp) bool {
	if strings.Contains(prompt, `@"`) {
		prompt = quotedTicketRE.ReplaceAllString(prompt, "@")
	}
	return command.MatchString(prompt)
}

// cursorModelPrefixes maps Cursor model IDs to the CLI slug prefix; the effort level is appended as "-<effort>".
var cursorModelPrefixes = map[string]string{
	"sonnet": "claude-sonnet-5-5",
	"opus":   "claude-opus-5-5",
	"sol":    "gpt-6.2-sol",
	"astra":  "gpt-6.3-astra",
	"grok":   "grok-4.7",
	"neon":   "gemini-4-neon",
}

// claudeModelIDs pins Claude models to explicit IDs so runs use the newest release even when the
// installed Claude Code's "opus"/"sonnet" aliases still point at an older one. Unlisted models use the alias.
var claudeModelIDs = map[string]string{
	"sonnet": "claude-sonnet-5-6",
}

// ResolveCLIModel validates the provider/model/effort tuple and returns the CLI --model identifier.
func (r *Runner) ResolveCLIModel(providerID, modelID string, effort EffortLevel) (string, error) {
	for _, p := range r.ListProviders() {
		if p.ID != providerID {
			continue
		}
		for _, m := range p.Models {
			if m.ID != modelID {
				continue
			}
			if p.ID == "cursor" {
				if len(m.Efforts) == 0 {
					// Effort-less models (Auto) ignore any effort carried over from a previous selection.
					return m.ID, nil
				}
				for _, e := range m.Efforts {
					if e == effort {
						return fmt.Sprintf("%s-%s", cursorModelPrefixes[m.ID], e), nil
					}
				}
				return "", fmt.Errorf("effort %q is not available for %s %s", effort, p.Name, m.Name)
			}
			for _, e := range m.Efforts {
				if e == effort {
					if p.ID == "claude" {
						if id, ok := claudeModelIDs[m.ID]; ok {
							return id, nil
						}
						return m.ID, nil
					}
					if p.ID == "openai" {
						return m.ID, nil
					}
					return fmt.Sprintf("gemini-4-%s-%s", m.ID, e), nil
				}
			}
			return "", fmt.Errorf("effort %q is not available for %s %s", effort, p.Name, m.Name)
		}
		return "", fmt.Errorf("unknown model %q for provider %s", modelID, p.Name)
	}
	return "", fmt.Errorf("unknown provider %q", providerID)
}

// buildAttachmentsPromptPrefix formats attached image paths so the agent inspects them with its native Read/vision tool.
func buildAttachmentsPromptPrefix(st *store.Store, projectID string, attachments []store.ChatAttachment, tickets ...store.Ticket) (string, string) {
	if st == nil || (len(attachments) == 0 && len(tickets) == 0) {
		return "", ""
	}
	type resolved struct {
		name string
		path string
	}
	var images []resolved
	var files []resolved
	seen := make(map[string]bool)
	add := func(att store.ChatAttachment, task string) {
		if seen[att.FileName] {
			return
		}
		absPath, err := st.ResolveChatAttachmentPath(projectID, att.FileName)
		if err != nil {
			return
		}
		seen[att.FileName] = true
		name := strings.TrimSpace(att.Name)
		if name == "" {
			name = att.FileName
		}
		if task != "" {
			name = fmt.Sprintf("Task %q: %s", task, name)
		}
		isImg := strings.HasPrefix(strings.ToLower(strings.TrimSpace(att.MimeType)), "image/") ||
			att.MimeType == ""
		item := resolved{name: name, path: absPath}
		if isImg {
			images = append(images, item)
		} else {
			files = append(files, item)
		}
	}
	for _, ticket := range tickets {
		if ticket.ProjectID == projectID {
			for _, image := range ticket.Images {
				add(image, ticket.Title)
			}
		}
	}
	for _, att := range attachments {
		add(att, "")
	}
	if len(images) == 0 && len(files) == 0 {
		return "", ""
	}
	var b strings.Builder
	if len(images) > 0 {
		b.WriteString("[Attached Images]\n")
		b.WriteString("The user attached the following image file(s). Inspect them using your file Read tool before answering:\n")
		for _, item := range images {
			b.WriteString("- ")
			b.WriteString(item.path)
			b.WriteString(" (")
			b.WriteString(item.name)
			b.WriteString(")\n")
		}
		b.WriteString("[/Attached Images]\n\n")
	}
	if len(files) > 0 {
		b.WriteString("[Attached Files]\n")
		b.WriteString("The user attached the following data file(s). Inspect them before answering:\n")
		for _, item := range files {
			b.WriteString("- ")
			b.WriteString(item.path)
			b.WriteString(" (")
			b.WriteString(item.name)
			b.WriteString(")\n")
		}
		b.WriteString("[/Attached Files]\n\n")
	}
	return b.String(), st.ChatAttachmentsDir(projectID)
}

// StartProjectPrompt launches agy, claude, or the Cursor agent CLI in stream-json mode, persists the chat turn, and streams events.
func (r *Runner) StartProjectPrompt(
	projectID, providerID, modelID string,
	effort EffortLevel,
	prompt, chatID, conversationID string,
	ticketIDs []string,
	attachments []store.ChatAttachment,
	workDir string,
) (StartedRun, error) {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" && len(attachments) == 0 {
		return StartedRun{}, errors.New("prompt or image attachment is required")
	}

	cliModel, err := r.ResolveCLIModel(providerID, modelID, effort)
	if err != nil {
		return StartedRun{}, err
	}
	if !r.modelSupportsEffort(providerID, modelID) {
		effort = ""
	}

	project, err := r.store.GetProject(projectID)
	if err != nil {
		return StartedRun{}, err
	}

	cliBin, cliPrefixArgs, err := findProviderCommand(providerID)
	if err != nil {
		return StartedRun{}, err
	}

	// Create or update the persisted chat session so global chat history reflects activity immediately.
	activeChatID := strings.TrimSpace(chatID)
	activeChatTitle := ""
	effectiveWorkDir := strings.TrimSpace(workDir)
	isNewChat := activeChatID == ""
	resumeConvID := ""
	handoffPrefix := ""
	titleInput := trimmed
	if titleInput == "" && len(attachments) > 0 {
		titleInput = strings.TrimSpace(attachments[0].Name)
		if titleInput == "" {
			titleInput = "Image"
		}
	}
	if isNewChat {
		created, err := r.store.CreateChat(project.ID, titleInput, providerID, modelID, string(effort))
		if err != nil {
			return StartedRun{}, fmt.Errorf("create chat: %w", err)
		}
		activeChatID = created.ID
		activeChatTitle = created.Title
		if effectiveWorkDir != "" && !strings.EqualFold(filepath.Clean(effectiveWorkDir), filepath.Clean(project.Folder)) {
			_, _ = r.store.SetChatWorkDir(activeChatID, effectiveWorkDir)
		}
	} else if chat, err := store.LookupChatSummary(r.store, activeChatID); err == nil {
		activeChatTitle = chat.Title
		savedWorkDir := strings.TrimSpace(chat.WorkDir)
		if effectiveWorkDir == "" {
			effectiveWorkDir = savedWorkDir
		} else if !strings.EqualFold(savedWorkDir, effectiveWorkDir) {
			_, _ = r.store.SetChatWorkDir(activeChatID, effectiveWorkDir)
			conversationID = ""
		}
	}

	if effectiveWorkDir == "" {
		effectiveWorkDir = project.Folder
	} else if info, statErr := os.Stat(effectiveWorkDir); statErr != nil || !info.IsDir() {
		effectiveWorkDir = project.Folder
	}

	var forkSession, forkAt, handoffDir string
	if !isNewChat {
		if providerID == "claude" {
			forkSession, forkAt = store.ClaudeForkPoint(r.store, activeChatID, effectiveWorkDir)
		}
		// A fork source is never the new thread's own resume ID. Only Claude's
		// subsequent stream can supply that ID.
		if forkSession == "" || forkAt == "" {
			resumeConvID, handoffPrefix, handoffDir = resolveProviderHandoff(r.store, activeChatID, providerID, conversationID)
		}
		_ = r.store.UpdateChatSession(activeChatID, resumeConvID, providerID, modelID, string(effort))
	}

	attachments = store.EnsureChatAttachmentsForProject(r.store, project.ID, attachments)
	attachmentsJSON := "[]"
	if len(attachments) > 0 {
		if b, err := json.Marshal(attachments); err == nil {
			attachmentsJSON = string(b)
		}
	}
	userMsg, _ := r.store.AppendChatMessage(store.ChatMessageRecord{
		ChatID:          activeChatID,
		Role:            "user",
		Text:            trimmed,
		AttachmentsJSON: attachmentsJSON,
	})
	tickets := referencedTickets(r.store, project.ID, ticketIDs)
	for _, ticket := range tickets {
		_ = r.store.AddChatTicket(activeChatID, ticket.ID)
	}

	modelDisplayName := r.modelDisplayName(providerID, modelID)
	runID := newRunID()
	runCtx, cancel := context.WithCancel(context.Background())

	bridgeURL := r.ensureBridge()
	useComputer := PromptRequestsComputerUse(trimmed)
	computerDir := ""
	cleanupComputer := func() {}
	if useComputer && r.computer != nil {
		computerDir = r.computer.BeginRun(r.store.DataDir(), runID, activeChatID, activeChatTitle, func() {
			r.CancelRun(runID)
		})
		cleanupComputer = func() {
			r.computer.EndRun(runID)
		}
	}
	mcpArgs, cleanupMCP, _ := prepareProviderMCPWithComputer(r.store.DataDir(), providerID, bridgeURL, project.ID, runID, activeChatID, useComputer)
	// Task images belong to the provider context, not the saved chat message.
	attachmentsPrefix, attachmentsDir := buildAttachmentsPromptPrefix(r.store, project.ID, attachments, tickets...)
	if attachmentsDir == "" {
		attachmentsDir = handoffDir
	}
	userPromptBody := trimmed
	if userPromptBody == "" && attachmentsPrefix != "" {
		userPromptBody = "Please inspect the attached image(s)."
	}
	worktreePrefix := ""
	if !strings.EqualFold(filepath.Clean(effectiveWorkDir), filepath.Clean(project.Folder)) {
		worktreePrefix = fmt.Sprintf("[Active Git Worktree]\nWorking directory: %s (isolated worktree of %s). Perform all file edits and git commands inside this worktree.\n[/Active Git Worktree]\n\n", effectiveWorkDir, project.Folder)
	}
	computerPrefix := ""
	if useComputer {
		computerPrefix = buildComputerUsePromptPrefix(providerID)
	}
	siblings := r.coordinator.ListActiveThreads(project.ID, runID)
	watch, err := r.watchDiagram(project.ID, runID, effectiveWorkDir)
	if err != nil {
		cleanupComputer()
		cleanupMCP()
		cancel()
		return StartedRun{}, err
	}
	imagePrefix := buildImageGenerationPromptPrefix(providerID, trimmed)
	generationStarted := time.Now()
	tools := runTools{providerID: providerID, computer: useComputer, image: imagePrefix != ""}
	toolAccessPrefix := ""
	if bridgeURL != "" {
		toolAccessPrefix = buildToolAccessPromptPrefix(tools)
	}
	effectivePrompt := buildTicketPromptPrefix(r.store, project.ID, tickets, bridgeURL, runID, siblings...) +
		computerPrefix +
		imagePrefix +
		modelPreviewInstructions +
		toolAccessPrefix +
		watch.instructions() +
		buildGlobalAgentsPrefix(r.store.DataDir()) +
		buildProjectContextPrefix(r.store, project.ID) +
		worktreePrefix +
		handoffPrefix +
		attachmentsPrefix +
		userPromptBody

	args := append([]string(nil), cliPrefixArgs...)
	useStdinPrompt := false
	switch providerID {
	case "openai":
		imagePaths := resolveImageAttachmentPaths(r.store, project.ID, attachments, tickets...)
		args = append(args, buildCodexExecArgs(cliModel, effort, resumeConvID, attachmentsDir, computerDir, imagePaths, mcpArgs)...)
		useStdinPrompt = true
	case "cursor":
		args = append(args,
			"-p", effectivePrompt,
			"--model", cliModel,
			"--output-format", "stream-json",
			"--stream-partial-output",
			"--force",
			"--trust",
		)
		if attachmentsDir != "" {
			args = append(args, "--add-dir", attachmentsDir)
		}
		if computerDir != "" && !strings.EqualFold(computerDir, attachmentsDir) {
			args = append(args, "--add-dir", computerDir)
		}
		args = append(args, mcpArgs...)
		if resumeConvID != "" {
			args = append(args, "--resume", resumeConvID)
		}
	case "claude":
		sessionArgs := claudeSessionArgs(resumeConvID, forkSession, forkAt)
		args = append(args, buildClaudeArgs(effectivePrompt, cliModel, effort, attachmentsDir, computerDir, mcpArgs, sessionArgs)...)
	default:
		args = append(args,
			"-p", effectivePrompt,
			"--model", cliModel,
			"--effort", string(effort),
			"--output-format", "stream-json",
			"--dangerously-skip-permissions",
		)
		if attachmentsDir != "" {
			args = append(args, "--add-dir", attachmentsDir)
		}
		if computerDir != "" && !strings.EqualFold(computerDir, attachmentsDir) {
			args = append(args, "--add-dir", computerDir)
		}
		args = append(args, mcpArgs...)
		if resumeConvID != "" {
			args = append(args, "--conversation", resumeConvID)
		}
	}

	runStarted := time.Now()
	cmd := exec.CommandContext(runCtx, cliBin, args...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Dir = effectiveWorkDir
	if useStdinPrompt {
		cmd.Stdin = strings.NewReader(effectivePrompt)
	}
	env := os.Environ()
	if providerID == "claude" {
		env = claudeEnvironment(env)
	}
	if dataDir := r.store.DataDir(); dataDir != "" {
		env = append(env, "STEEL_HOME="+dataDir)
	}
	env = append(env, "STEEL_WORKDIR="+effectiveWorkDir)
	if bridgeURL != "" {
		env = append(
			env,
			"STEEL_API_URL="+bridgeURL,
			"STEEL_MCP_URL="+buildMCPEndpointURL(bridgeURL, project.ID, runID, activeChatID),
			"STEEL_PROJECT_ID="+project.ID,
			"STEEL_RUN_ID="+runID,
			"STEEL_CHAT_ID="+activeChatID,
		)
	}
	cmd.Env = env
	configureChildProcess(cmd)

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		cleanupComputer()
		cleanupMCP()
		cancel()
		return StartedRun{}, fmt.Errorf("open %s stdout: %w", providerID, err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		cleanupComputer()
		cleanupMCP()
		cancel()
		return StartedRun{}, fmt.Errorf("start %s: %w", providerID, err)
	}

	parts := newTimeline()
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}

	r.mu.Lock()
	r.active[runID] = activeRun{cancel: cancel, pid: pid, chatID: activeChatID, tools: tools, tl: parts, diagram: watch}
	r.mu.Unlock()
	r.coordinator.RegisterRun(runID, activeChatID, activeChatTitle, project.ID, effectiveWorkDir, providerID, modelDisplayName, ticketIDs)

	// Start once at dispatch, independently of the reply's progress or outcome.
	go r.generateChatTitle(activeChatID, userMsg.ID, titleInput, runTitleAgent)

	// Persist the assistant reply up front and checkpoint it while streaming, so an app restart mid-run
	// (e.g. wails dev rebuilding after the agent edits this repo) keeps everything streamed so far.
	var assistantMsgID string
	if r.store != nil {
		if placeholder, err := r.store.AppendChatMessage(store.ChatMessageRecord{
			ChatID:     activeChatID,
			Role:       "assistant",
			ProviderID: providerID,
			ModelName:  modelDisplayName,
			Effort:     string(effort),
			Error:      interruptedRunError,
		}); err == nil {
			assistantMsgID = placeholder.ID
		}
	}

	started := StartedRun{RunID: runID, ChatID: activeChatID, UserMessageID: userMsg.ID, AssistantMessageID: assistantMsgID}
	go func() {
		defer func() {
			cleanupComputer()
			r.cancelQuestionsForRun(runID)
			r.coordinator.UnregisterRun(runID)
			r.mu.Lock()
			delete(r.active, runID)
			r.mu.Unlock()
			cleanupMCP()
			cancel()
		}()

		scanner := bufio.NewScanner(stdoutPipe)
		// Allow large tool outputs (up to 4 MB per NDJSON event line).
		scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

		var runStateMu sync.Mutex
		var streamedText strings.Builder
		var lastTextPartID string
		var finalResponse string
		var finalConvID = resumeConvID
		var claudeMessageUUID string
		var finalDuration float64
		var sawResult bool
		var sawError bool
		var streamErr string
		var rawLines []string
		var generatedJSON string

		writeAssistant := func(text, errMsg string) {
			partsJSON := "[]"
			if b, err := json.Marshal(parts.finish()); err == nil {
				partsJSON = string(b)
			}
			record := store.ChatMessageRecord{
				ID:              assistantMsgID,
				ChatID:          activeChatID,
				Role:            "assistant",
				Text:            text,
				PartsJSON:       partsJSON,
				AttachmentsJSON: generatedJSON,
				ProviderID:      providerID,
				ModelName:       modelDisplayName,
				Effort:          string(effort),
				DurationSeconds: finalDuration,
				Error:           errMsg,
			}
			if assistantMsgID == "" || r.store.UpdateChatMessage(record) != nil {
				record.ID = ""
				if saved, err := r.store.AppendChatMessage(record); err == nil {
					assistantMsgID = saved.ID
				}
			}
		}

		savedConvID := resumeConvID
		var lastCheckpoint time.Time
		checkpoint := func(force bool) {
			if r.store == nil {
				return
			}
			runStateMu.Lock()
			defer runStateMu.Unlock()
			if finalConvID != savedConvID {
				// Save the session ID immediately so an interrupted chat can still be resumed.
				_ = r.store.UpdateChatSession(activeChatID, finalConvID, providerID, modelID, string(effort))
				_ = r.store.UpsertChatProviderSession(activeChatID, providerID, finalConvID, assistantMsgID)
				savedConvID = finalConvID
			}
			if !force && time.Since(lastCheckpoint) < checkpointInterval {
				return
			}
			lastCheckpoint = time.Now()
			writeAssistant(strings.TrimSpace(streamedText.String()), interruptedRunError)
		}

		r.mu.Lock()
		if ar, ok := r.active[runID]; ok {
			ar.checkpoint = checkpoint
			r.active[runID] = ar
		}
		r.mu.Unlock()

		saveAssistant := func(text, errMsg string) {
			if r.store == nil {
				return
			}
			runStateMu.Lock()
			defer runStateMu.Unlock()
			parts.ensureText(text)
			_ = r.store.UpdateChatSession(activeChatID, finalConvID, providerID, modelID, string(effort))
			writeAssistant(text, errMsg)
			_ = r.store.UpsertChatProviderSession(activeChatID, providerID, finalConvID, assistantMsgID)
		}

		var collector *imageCollector
		var generated []store.ChatAttachment
		var waitingForImage bool
		startImages := func() {
			if collector == nil {
				collector = newImageCollector(providerID, effectiveWorkDir, generationStarted)
			}
			if !waitingForImage {
				waitingForImage = true
				r.send(StreamEvent{RunID: runID, ChatID: activeChatID, Kind: "image_generation"})
			}
		}
		// Keep the existing preview event wire format. Each snapshot carries
		// its MIME type so images and models can coexist on the same turn.
		publishPreviews := func(previews []store.ChatAttachment) {
			if len(previews) == 0 {
				return
			}
			generated = append(generated, previews...)
			waitingForImage = false
			data, _ := json.Marshal(generated)
			runStateMu.Lock()
			generatedJSON = string(data)
			runStateMu.Unlock()
			checkpoint(true)
			r.send(StreamEvent{RunID: runID, ChatID: activeChatID, Kind: "image_generation", Images: generated})
		}
		publishImages := func(output string) {
			if collector != nil && output != "" {
				publishPreviews(collector.collect(r.store, project.ID, output))
			}
		}
		if imagePrefix != "" {
			startImages()
		}

		imageSteps := make(map[int]bool)
		codexState := newCodexStreamState()
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var events []StreamEvent
			var isStreamJSON bool
			if providerID == "openai" {
				events, isStreamJSON = parseCodexStreamLinesWithStatus(runID, line, codexState)
			} else {
				events, isStreamJSON = parseProviderStreamLines(providerID, runID, line, &claudeMessageUUID)
			}
			if len(events) == 0 {
				if !isStreamJSON {
					rawLines = append(rawLines, line)
				}
				continue
			}
			for _, ev := range events {
				ev.ChatID = activeChatID
				if forkSession != "" && ev.ConversationID == forkSession {
					ev.ConversationID = ""
				}
				if ev.ConversationID != "" {
					runStateMu.Lock()
					finalConvID = ev.ConversationID
					runStateMu.Unlock()
				}
				switch ev.Kind {
				case "block_start":
					parts.breakBlock()
				case "thinking":
					ev.PartID = parts.appendDelta(ev.Kind, ev.StepIndex, ev.Delta)
					r.send(ev)
				case "text":
					ev.PartID = parts.appendDelta(ev.Kind, ev.StepIndex, ev.Delta)
					// Separate text blocks with a paragraph break so a fallback final response never glues them together.
					runStateMu.Lock()
					if ev.PartID != lastTextPartID && streamedText.Len() > 0 {
						streamedText.WriteString("\n\n")
					}
					lastTextPartID = ev.PartID
					streamedText.WriteString(ev.Delta)
					runStateMu.Unlock()
					r.send(ev)
				case "tool_start":
					if nativeImageTools[providerID] != "" && isImageTool(ev.ToolName, ev.ToolSummary) {
						imageSteps[ev.StepIndex] = true
						startImages()
					}
					ev.PartID = toolPartID(ev.StepIndex)
					r.coordinator.RecordToolActivity(runID, ev.ToolName, ev.ToolSummary)
					parts.upsertTool(ToolCall{
						StepIndex: ev.StepIndex,
						Name:      ev.ToolName,
						Summary:   ev.ToolSummary,
						Status:    "running",
					})
					r.send(ev)
				case "tool_done":
					// Some subagent completions omit the name and parameters seen at start.
					if imageSteps[ev.StepIndex] || (nativeImageTools[providerID] != "" && isImageTool(ev.ToolName, ev.ToolSummary)) {
						delete(imageSteps, ev.StepIndex)
						if collector == nil {
							startImages()
						}
						publishImages(ev.ToolOutput)
					}
					if ev.ToolName == "" && !parts.hasTool(ev.StepIndex) {
						// Completion for a suppressed rich-rendered tool (e.g. checklist or ask_user).
						continue
					}
					ev.PartID = toolPartID(ev.StepIndex)
					parts.upsertTool(ToolCall{
						StepIndex:       ev.StepIndex,
						Name:            ev.ToolName,
						Summary:         ev.ToolSummary,
						Output:          ev.ToolOutput,
						Status:          "done",
						DurationSeconds: ev.DurationSeconds,
					})
					r.send(ev)
				case "checklist":
					if ev.Checklist != nil && len(ev.Checklist.Items) > 0 {
						merged := parts.upsertChecklist(*ev.Checklist)
						ev.PartID = "checklist"
						ev.Checklist = &merged
						r.send(ev)
					}
				case "question_request", "question_resolved":
					if ev.Question != nil && len(ev.Question.Questions) > 0 {
						parts.upsertQuestion(*ev.Question)
						ev.PartID = questionPartID(ev.Question.QuestionID)
						r.send(ev)
					}
				case "done":
					sawResult = true
					finalResponse = ev.Delta
					finalDuration = ev.DurationSeconds
					if finalDuration <= 0 {
						finalDuration = time.Since(runStarted).Seconds()
					}
				case "error":
					sawError = true
					if msg := strings.TrimSpace(ev.Error); msg != "" {
						streamErr = msg
					}
				default:
					r.send(ev)
				}
				if ev.Kind != "done" && ev.Kind != "error" {
					checkpoint(ev.Kind == "init" || ev.Kind == "tool_start" || ev.Kind == "tool_done" || ev.Kind == "checklist" || ev.Kind == "question_request" || ev.Kind == "question_resolved")
				}
			}
		}

		scanErr := scanner.Err()
		waitErr := cmd.Wait()
		// A fallback review can outlive the worker. Never cancel a recycled PID.
		r.mu.Lock()
		ar := r.active[runID]
		ar.pid = 0
		r.active[runID] = ar
		r.mu.Unlock()
		previewText := finalResponse
		if previewText == "" {
			previewText = streamedText.String()
		}
		publishImages(previewText)
		publishPreviews(collectModelPreviews(r.store, project.ID, effectiveWorkDir, generationStarted, previewText))
		reviewErr := r.finishDiagramReview(runCtx, watch, titleModel{providerID, cliModel, effort})
		if runCtx.Err() != nil {
			saveAssistant(strings.TrimSpace(streamedText.String()), "Stopped")
			r.send(StreamEvent{RunID: runID, ChatID: activeChatID, ConversationID: finalConvID, Kind: "error", Error: "Stopped"})
			return
		}
		if waitErr != nil || sawError || scanErr != nil {
			errMsg := resolveRunError(streamErr, stderr.String(), rawLines, scanErr, waitErr)
			saveAssistant(strings.TrimSpace(streamedText.String()), errMsg)
			r.send(StreamEvent{RunID: runID, ChatID: activeChatID, ConversationID: finalConvID, Kind: "error", Error: errMsg})
			return
		}

		if finalResponse == "" {
			finalResponse = streamedText.String()
		}
		if finalResponse == "" && !sawResult && len(rawLines) > 0 {
			finalResponse = strings.Join(rawLines, "\n")
		}
		finalResponse = strings.TrimSpace(finalResponse)

		if reviewErr != nil {
			msg := "Architecture review pending — retry in project documentation: " + reviewErr.Error()
			saveAssistant(finalResponse, msg)
			r.send(StreamEvent{RunID: runID, ChatID: activeChatID, ConversationID: finalConvID, Kind: "error", Error: msg})
			return
		}
		saveAssistant(finalResponse, "")
		if r.store != nil {
			if claudeMessageUUID != "" && finalConvID != "" && assistantMsgID != "" {
				_ = store.SaveClaudePoint(r.store, assistantMsgID, finalConvID, claudeMessageUUID, effectiveWorkDir)
			}
			_, _ = r.store.RecordProjectPrompt(project.ID, trimmed, finalResponse)
		}

		thread, _ := r.coordinator.FindActiveThreadByChatOrRun("", runID)
		r.send(StreamEvent{
			RunID:           runID,
			ChatID:          activeChatID,
			Kind:            "done",
			OutputFile:      completionFile(effectiveWorkDir, generationStarted, finalResponse, thread.RecentFiles),
			ConversationID:  finalConvID,
			Delta:           finalResponse,
			DurationSeconds: finalDuration,
		})
	}()

	return started, nil
}

func (r *Runner) modelDisplayName(providerID, modelID string) string {
	for _, p := range r.ListProviders() {
		if p.ID != providerID {
			continue
		}
		for _, m := range p.Models {
			if m.ID == modelID {
				return m.Name
			}
		}
	}
	return modelID
}

// CancelRun aborts an active streaming agent run.
func (r *Runner) CancelRun(runID string) {
	if r.computer != nil {
		r.computer.EndRun(runID)
	}
	r.cancelQuestionsForRun(runID)
	r.coordinator.UnregisterRun(runID)
	r.mu.Lock()
	run, ok := r.active[runID]
	r.mu.Unlock()
	if ok {
		run.cancel()
		if run.pid > 0 {
			go killProcessTree(run.pid)
		}
	}
}

// CancelAll aborts every active agent run (called on app shutdown).
func (r *Runner) CancelAll() {
	if r.cancelTitles != nil {
		r.cancelTitles()
	}
	r.cancelQuestionsForRun("")
	r.mu.Lock()
	targets := make([]activeRun, 0, len(r.active))
	runIDs := make([]string, 0, len(r.active))
	for id, run := range r.active {
		runIDs = append(runIDs, id)
		targets = append(targets, run)
	}
	r.mu.Unlock()
	for _, id := range runIDs {
		r.coordinator.UnregisterRun(id)
	}
	for _, run := range targets {
		run.cancel()
		if run.pid > 0 {
			killProcessTree(run.pid)
		}
	}
	if r.computer != nil {
		r.computer.Close()
	}
	cleanupAllAgyMCPServers()
	cleanupAllCodexHooks()
}

func (r *Runner) chatIDForRun(runID string) string {
	r.mu.Lock()
	run, ok := r.active[runID]
	r.mu.Unlock()
	if ok {
		return run.chatID
	}
	return ""
}

type agyStreamEnvelope struct {
	Event          string `json:"event"`
	ConversationID string `json:"conversation_id"`
	StepUpdate     *struct {
		ConversationID  string  `json:"conversation_id"`
		StepIndex       int     `json:"step_index"`
		State           string  `json:"state"`
		StepType        string  `json:"step_type"`
		TextDelta       string  `json:"text_delta"`
		ThinkingDelta   string  `json:"thinking_delta"`
		ToolName        string  `json:"tool_name"`
		DurationSeconds float64 `json:"duration_seconds"`
		ToolInfo        *struct {
			Name       string         `json:"name"`
			Parameters map[string]any `json:"parameters"`
			Output     string         `json:"output"`
		} `json:"tool_info"`
	} `json:"step_update"`
	Result *struct {
		ConversationID  string  `json:"conversation_id"`
		Status          string  `json:"status"`
		Response        string  `json:"response"`
		DurationSeconds float64 `json:"duration_seconds"`
	} `json:"result"`
}

// resolveRunError picks the most readable error message when an agent run fails,
// preferring structured provider errors over stderr, plain stdout lines, or process exit codes.
func resolveRunError(streamErr, stderrText string, rawLines []string, scanErr, waitErr error) string {
	if msg := strings.TrimSpace(streamErr); msg != "" {
		return msg
	}
	if msg := strings.TrimSpace(stderrText); msg != "" {
		return msg
	}
	if msg := strings.TrimSpace(strings.Join(rawLines, "\n")); msg != "" {
		return msg
	}
	if scanErr != nil {
		return scanErr.Error()
	}
	if waitErr != nil {
		return waitErr.Error()
	}
	return "Agent run failed"
}

const claudeCodingGuidance = "Prefer focused patches and compact, table-driven regression tests. Handle equivalent inputs consistently unless specified otherwise. Verify behavior and edge cases. Keep progress and final summaries brief."

func buildClaudeArgs(prompt, model string, effort EffortLevel, attachmentsDir, computerDir string, mcpArgs, sessionArgs []string) []string {
	args := []string{
		"-p", prompt,
		"--model", model,
		"--effort", string(effort),
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		"--dangerously-skip-permissions",
	}
	if attachmentsDir != "" {
		args = append(args, "--add-dir", attachmentsDir)
	}
	if computerDir != "" && !strings.EqualFold(computerDir, attachmentsDir) {
		args = append(args, "--add-dir", computerDir)
	}
	args = append(args, mcpArgs...)
	args = append(args, sessionArgs...)
	// Only this model and effort have been benchmarked with the guidance.
	if model == "claude-sonnet-5-6" && effort == EffortMedium {
		args = append(args, "--append-system-prompt", claudeCodingGuidance)
	}
	return args
}

func claudeSessionArgs(resumeID, forkSession, forkAt string) []string {
	if forkSession != "" && forkAt != "" {
		return []string{"--resume", forkSession, "--fork-session", "--resume-session-at", forkAt}
	}
	if resumeID != "" {
		return []string{"--resume", resumeID}
	}
	return nil
}

func parseProviderStreamLines(providerID, runID, line string, claudeMessageUUID *string) ([]StreamEvent, bool) {
	switch providerID {
	case "openai":
		return parseCodexStreamLinesWithStatus(runID, line, nil)
	case "claude":
		return parseClaudeStreamLinesWithStatus(runID, line, claudeMessageUUID)
	case "cursor":
		ev, ok, isJSON := parseCursorStreamLineWithStatus(runID, line)
		if ok {
			return []StreamEvent{ev}, true
		}
		return nil, isJSON
	}
	ev, ok, isJSON := parseStreamLineWithStatus(runID, line)
	if ok {
		return []StreamEvent{ev}, true
	}
	return nil, isJSON
}

// cursorStreamEnvelope is one NDJSON line from `agent --output-format stream-json --stream-partial-output`.
type cursorStreamEnvelope struct {
	Type        string `json:"type"`
	Subtype     string `json:"subtype"`
	SessionID   string `json:"session_id"`
	CallID      string `json:"call_id"`
	Text        string `json:"text"`
	Result      string `json:"result"`
	DurationMS  int64  `json:"duration_ms"`
	IsError     bool   `json:"is_error"`
	TimestampMS *int64 `json:"timestamp_ms"`
	Message     *struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"message"`
	ToolCall map[string]json.RawMessage `json:"tool_call"`
}

// cursorToolCallPayload is the body of a typed tool call such as readToolCall or shellToolCall.
type cursorToolCallPayload struct {
	Args   map[string]any `json:"args"`
	Result map[string]any `json:"result"`
}

// cursorToolName turns a tool_call key like "readToolCall" into a short display name like "read".
func cursorToolName(key string) string {
	name := strings.TrimSuffix(key, "ToolCall")
	if name == "" {
		return key
	}
	return name
}

// normalizeMCPProviderName strips Cursor's generated "plugin-<dir>-<server>" wrapper
// (e.g. "plugin-cursor-ee6a5b3b-steel" or "plugin-steel-steel" -> "steel").
func normalizeMCPProviderName(provider string) string {
	p := strings.TrimSpace(provider)
	if p == "" {
		return ""
	}
	low := strings.ToLower(p)
	if low == mcpServerName || (strings.HasPrefix(low, "plugin-") && strings.HasSuffix(low, "-"+mcpServerName)) {
		return mcpServerName
	}
	if strings.HasPrefix(low, "plugin-") {
		rest := p[len("plugin-"):]
		if len(rest)%2 == 1 {
			mid := len(rest) / 2
			if rest[mid] == '-' && strings.EqualFold(rest[:mid], rest[mid+1:]) {
				return rest[:mid]
			}
		}
		return rest
	}
	return p
}

// formatClaudeToolName converts Claude's "mcp__<server>__<tool>" naming into "<server>:<tool>".
func formatClaudeToolName(name string) string {
	trimmed := strings.TrimSpace(name)
	if strings.HasPrefix(trimmed, "mcp__") {
		rest := trimmed[len("mcp__"):]
		if server, tool, ok := strings.Cut(rest, "__"); ok && server != "" && tool != "" {
			return normalizeMCPProviderName(server) + ":" + tool
		}
	}
	return trimmed
}

// cursorToolOutput extracts the readable output from a completed Cursor tool result.
func cursorToolOutput(result map[string]any) string {
	if result == nil {
		return ""
	}
	body, _ := result["success"].(map[string]any)
	if body == nil {
		body, _ = result["error"].(map[string]any)
	}
	if body == nil {
		return ""
	}
	for _, key := range []string{"stdout", "content", "output", "text", "message", "error"} {
		if s, ok := body[key].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	// MCP tool results often return content as an array of text items.
	if items, ok := body["content"].([]any); ok {
		var parts []string
		for _, item := range items {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if s, ok := m["text"].(string); ok && strings.TrimSpace(s) != "" {
				parts = append(parts, strings.TrimSpace(s))
				continue
			}
			if nested, ok := m["text"].(map[string]any); ok {
				if s, ok := nested["text"].(string); ok && strings.TrimSpace(s) != "" {
					parts = append(parts, strings.TrimSpace(s))
				}
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	return ""
}

func parseCursorStreamLine(runID, line string) (StreamEvent, bool) {
	ev, ok, _ := parseCursorStreamLineWithStatus(runID, line)
	return ev, ok
}

func parseCursorStreamLineWithStatus(runID, line string) (StreamEvent, bool, bool) {
	if len(line) == 0 || line[0] != '{' {
		return StreamEvent{}, false, false
	}
	var env cursorStreamEnvelope
	if err := json.Unmarshal([]byte(line), &env); err != nil || env.Type == "" {
		return StreamEvent{}, false, false
	}

	switch env.Type {
	case "system":
		if env.Subtype == "init" {
			return StreamEvent{RunID: runID, Kind: "init", ConversationID: env.SessionID}, true, true
		}
	case "thinking":
		if env.Subtype == "delta" && env.Text != "" {
			return StreamEvent{
				RunID:          runID,
				Kind:           "thinking",
				ConversationID: env.SessionID,
				Delta:          env.Text,
			}, true, true
		}
	case "assistant":
		// With --stream-partial-output only delta messages carry timestamp_ms; the trailing
		// message repeats the full text, so skip it to avoid duplicating the answer.
		if env.Message == nil || env.TimestampMS == nil {
			return StreamEvent{}, false, true
		}
		var text strings.Builder
		for _, block := range env.Message.Content {
			if block.Type == "text" {
				text.WriteString(block.Text)
			}
		}
		if text.Len() == 0 {
			return StreamEvent{}, false, true
		}
		return StreamEvent{
			RunID:          runID,
			Kind:           "text",
			ConversationID: env.SessionID,
			Delta:          text.String(),
		}, true, true
	case "tool_call":
		kind := "tool_start"
		if env.Subtype == "completed" {
			kind = "tool_done"
		} else if env.Subtype != "started" {
			return StreamEvent{}, false, true
		}
		ev := StreamEvent{
			RunID:          runID,
			Kind:           kind,
			StepIndex:      claudeToolStepIndex(env.CallID),
			ConversationID: env.SessionID,
		}
		for key, raw := range env.ToolCall {
			var payload cursorToolCallPayload
			if err := json.Unmarshal(raw, &payload); err != nil {
				continue
			}
			if key == "function" {
				var fn struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}
				if err := json.Unmarshal(raw, &fn); err == nil {
					ev.ToolName = fn.Name
					if kind == "tool_done" && isImageTool(fn.Name, "") {
						ev.ToolOutput = cursorImageOutput(payload.Result)
					}
					var args map[string]any
					_ = json.Unmarshal([]byte(fn.Arguments), &args)
					if isSteelAskUserToolName(fn.Name) || isSteelChecklistToolName(fn.Name) {
						return StreamEvent{}, false, true
					}
					if isChecklistToolName(fn.Name) {
						if block, ok := extractChecklistFromParams(fn.Name, args, nil); ok {
							return StreamEvent{
								RunID:          runID,
								Kind:           "checklist",
								ConversationID: env.SessionID,
								PartID:         "checklist",
								Checklist:      &block,
							}, true, true
						}
						return StreamEvent{}, false, true
					}
					if isNativeQuestionToolName(fn.Name) {
						if qBlock, ok := extractQuestionFromParams(env.CallID, args, nil, kind == "tool_done"); ok {
							qKind := "question_request"
							if qBlock.Status != "pending" {
								qKind = "question_resolved"
							}
							return StreamEvent{
								RunID:          runID,
								Kind:           qKind,
								ConversationID: env.SessionID,
								PartID:         questionPartID(qBlock.QuestionID),
								Question:       &qBlock,
							}, true, true
						}
						return StreamEvent{}, false, true
					}
					if args != nil {
						ev.ToolSummary = summarizeToolParams(args)
					}
				}
				break
			}
			if key == "mcpToolCall" {
				toolName, _ := payload.Args["toolName"].(string)
				if toolName == "" {
					toolName, _ = payload.Args["name"].(string)
				}
				rawProvider, _ := payload.Args["providerIdentifier"].(string)
				provider := normalizeMCPProviderName(rawProvider)
				switch {
				case provider != "" && toolName != "":
					ev.ToolName = provider + ":" + toolName
				case toolName != "":
					ev.ToolName = toolName
				default:
					ev.ToolName = "mcp"
				}
				if isSteelAskUserToolName(ev.ToolName) || isSteelChecklistToolName(ev.ToolName) {
					return StreamEvent{}, false, true
				}
				if nestedArgs, ok := payload.Args["args"].(map[string]any); ok {
					ev.ToolSummary = summarizeToolParams(nestedArgs)
				}
				if kind == "tool_done" {
					ev.ToolOutput = cursorToolOutput(payload.Result)
				}
				break
			}
			toolName := cursorToolName(key)
			if isSteelAskUserToolName(toolName) || isSteelChecklistToolName(toolName) {
				return StreamEvent{}, false, true
			}
			if isChecklistToolName(key) || isChecklistToolName(toolName) {
				if block, ok := extractChecklistFromParams(toolName, payload.Args, payload.Result); ok {
					return StreamEvent{
						RunID:          runID,
						Kind:           "checklist",
						ConversationID: env.SessionID,
						PartID:         "checklist",
						Checklist:      &block,
					}, true, true
				}
				return StreamEvent{}, false, true
			}
			if isNativeQuestionToolName(key) || isNativeQuestionToolName(toolName) {
				if qBlock, ok := extractQuestionFromParams(env.CallID, payload.Args, payload.Result, kind == "tool_done"); ok {
					qKind := "question_request"
					if qBlock.Status != "pending" {
						qKind = "question_resolved"
					}
					return StreamEvent{
						RunID:          runID,
						Kind:           qKind,
						ConversationID: env.SessionID,
						PartID:         questionPartID(qBlock.QuestionID),
						Question:       &qBlock,
					}, true, true
				}
				return StreamEvent{}, false, true
			}
			ev.ToolName = toolName
			ev.ToolSummary = summarizeToolParams(payload.Args)
			if kind == "tool_done" {
				if isImageTool(toolName, "") {
					ev.ToolOutput = cursorImageOutput(payload.Result)
				} else {
					ev.ToolOutput = cursorToolOutput(payload.Result)
				}
			}
			break
		}
		return ev, true, true
	case "result":
		if env.IsError {
			return StreamEvent{
				RunID:          runID,
				Kind:           "error",
				ConversationID: env.SessionID,
				Error:          env.Result,
			}, true, true
		}
		return StreamEvent{
			RunID:           runID,
			Kind:            "done",
			ConversationID:  env.SessionID,
			Delta:           env.Result,
			DurationSeconds: float64(env.DurationMS) / 1000.0,
		}, true, true
	}
	return StreamEvent{}, false, true
}

type claudeStreamEnvelope struct {
	Type              string   `json:"type"`
	Subtype           string   `json:"subtype"`
	SessionID         string   `json:"session_id"`
	UUID              string   `json:"uuid"`
	ParentToolUseID   string   `json:"parent_tool_use_id"`
	Result            string   `json:"result"`
	Duration          int64    `json:"duration_ms"`
	IsError           bool     `json:"is_error"`
	IsAPIErrorMessage bool     `json:"is_api_error_message"`
	Error             string   `json:"error"`
	Errors            []string `json:"errors"`
	Message           *struct {
		Content []struct {
			Type      string         `json:"type"`
			Text      string         `json:"text"`
			ID        string         `json:"id"`
			Name      string         `json:"name"`
			Input     map[string]any `json:"input"`
			ToolUseID string         `json:"tool_use_id"`
			Content   any            `json:"content"`
		} `json:"content"`
	} `json:"message"`
	Event *struct {
		Type  string `json:"type"`
		Delta *struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
		} `json:"delta"`
	} `json:"event"`
}

func claudeToolStepIndex(toolUseID string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(toolUseID))
	return int(h.Sum32() & 0x7fffffff)
}

func extractClaudeToolOutput(content any) string {
	switch v := content.(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		var parts []string
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				if t, ok := m["text"].(string); ok && strings.TrimSpace(t) != "" {
					parts = append(parts, strings.TrimSpace(t))
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func parseClaudeStreamLine(runID, line string) (StreamEvent, bool) {
	events := parseClaudeStreamLines(runID, line)
	if len(events) == 0 {
		return StreamEvent{}, false
	}
	return events[0], true
}

func parseClaudeStreamLines(runID, line string) []StreamEvent {
	events, _ := parseClaudeStreamLinesWithStatus(runID, line, nil)
	return events
}

func parseClaudeStreamLinesWithStatus(runID, line string, claudeMessageUUID *string) ([]StreamEvent, bool) {
	if len(line) == 0 || line[0] != '{' {
		return nil, false
	}
	var env claudeStreamEnvelope
	if err := json.Unmarshal([]byte(line), &env); err != nil || env.Type == "" {
		return nil, false
	}

	switch env.Type {
	case "system":
		if env.Subtype == "init" {
			return []StreamEvent{{
				RunID:          runID,
				Kind:           "init",
				ConversationID: env.SessionID,
			}}, true
		}
	case "assistant":
		if env.Message == nil {
			return nil, true
		}
		if env.IsAPIErrorMessage {
			var errParts []string
			for _, block := range env.Message.Content {
				if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
					errParts = append(errParts, strings.TrimSpace(block.Text))
				}
			}
			errMsg := strings.TrimSpace(strings.Join(errParts, "\n"))
			if errMsg == "" {
				errMsg = strings.TrimSpace(env.Error)
			}
			if errMsg == "" {
				errMsg = "Claude API error"
			}
			return []StreamEvent{{
				RunID:          runID,
				Kind:           "error",
				ConversationID: env.SessionID,
				Error:          errMsg,
			}}, true
		}
		// Claude emits several assistant envelopes per turn. Only the last
		// top-level assistant UUID identifies the inclusive native cutoff.
		if claudeMessageUUID != nil && env.ParentToolUseID == "" {
			*claudeMessageUUID = env.UUID
		}
		var out []StreamEvent
		for _, block := range env.Message.Content {
			if block.Type == "tool_use" {
				if isSteelAskUserToolName(block.Name) || isSteelChecklistToolName(block.Name) {
					continue
				}
				if isChecklistToolName(block.Name) {
					if cl, ok := extractChecklistFromParams(block.Name, block.Input, nil); ok {
						out = append(out, StreamEvent{
							RunID:          runID,
							Kind:           "checklist",
							ConversationID: env.SessionID,
							PartID:         "checklist",
							Checklist:      &cl,
						})
					}
					continue
				}
				if isNativeQuestionToolName(block.Name) {
					if qBlock, ok := extractQuestionFromParams(block.ID, block.Input, nil, false); ok {
						out = append(out, StreamEvent{
							RunID:          runID,
							Kind:           "question_request",
							ConversationID: env.SessionID,
							PartID:         questionPartID(qBlock.QuestionID),
							Question:       &qBlock,
						})
					}
					continue
				}
				out = append(out, StreamEvent{
					RunID:          runID,
					Kind:           "tool_start",
					StepIndex:      claudeToolStepIndex(block.ID),
					ConversationID: env.SessionID,
					ToolName:       formatClaudeToolName(block.Name),
					ToolSummary:    summarizeToolParams(block.Input),
				})
			}
		}
		return out, true
	case "user":
		if env.Message == nil {
			return nil, true
		}
		var out []StreamEvent
		for _, block := range env.Message.Content {
			if block.Type == "tool_result" {
				out = append(out, StreamEvent{
					RunID:          runID,
					Kind:           "tool_done",
					StepIndex:      claudeToolStepIndex(block.ToolUseID),
					ConversationID: env.SessionID,
					ToolOutput:     extractClaudeToolOutput(block.Content),
				})
			}
		}
		return out, true
	case "stream_event":
		if env.Event == nil {
			return nil, true
		}
		if env.Event.Type == "content_block_start" {
			// Each content block is a separate paragraph or tool call; never glue adjacent blocks together.
			return []StreamEvent{{RunID: runID, Kind: "block_start", ConversationID: env.SessionID}}, true
		}
		if env.Event.Type != "content_block_delta" || env.Event.Delta == nil {
			return nil, true
		}
		if env.Event.Delta.Thinking != "" {
			return []StreamEvent{{
				RunID:          runID,
				Kind:           "thinking",
				ConversationID: env.SessionID,
				Delta:          env.Event.Delta.Thinking,
			}}, true
		}
		if env.Event.Delta.Text != "" {
			return []StreamEvent{{
				RunID:          runID,
				Kind:           "text",
				ConversationID: env.SessionID,
				Delta:          env.Event.Delta.Text,
			}}, true
		}
	case "result":
		if env.IsError {
			errMsg := strings.TrimSpace(env.Result)
			if errMsg == "" && len(env.Errors) > 0 {
				errMsg = strings.TrimSpace(strings.Join(env.Errors, "\n"))
			}
			return []StreamEvent{{
				RunID:          runID,
				Kind:           "error",
				ConversationID: env.SessionID,
				Error:          errMsg,
			}}, true
		}
		return []StreamEvent{{
			RunID:           runID,
			Kind:            "done",
			ConversationID:  env.SessionID,
			Delta:           env.Result,
			DurationSeconds: float64(env.Duration) / 1000.0,
		}}, true
	}
	return nil, true
}

// parseStreamLine converts one agy --output-format stream-json line into a UI StreamEvent.
func parseStreamLine(runID, line string) (StreamEvent, bool) {
	ev, ok, _ := parseStreamLineWithStatus(runID, line)
	return ev, ok
}

func parseStreamLineWithStatus(runID, line string) (StreamEvent, bool, bool) {
	if len(line) == 0 || line[0] != '{' {
		return StreamEvent{}, false, false
	}
	var env agyStreamEnvelope
	if err := json.Unmarshal([]byte(line), &env); err != nil || env.Event == "" {
		return StreamEvent{}, false, false
	}

	switch env.Event {
	case "init":
		return StreamEvent{
			RunID:          runID,
			Kind:           "init",
			ConversationID: env.ConversationID,
		}, true, true

	case "step_update":
		su := env.StepUpdate
		if su == nil {
			return StreamEvent{}, false, true
		}
		if su.StepType == "agent_response" {
			if su.ThinkingDelta != "" {
				return StreamEvent{
					RunID:          runID,
					Kind:           "thinking",
					StepIndex:      su.StepIndex,
					ConversationID: su.ConversationID,
					Delta:          su.ThinkingDelta,
				}, true, true
			}
			if su.TextDelta != "" {
				return StreamEvent{
					RunID:          runID,
					Kind:           "text",
					StepIndex:      su.StepIndex,
					ConversationID: su.ConversationID,
					Delta:          su.TextDelta,
				}, true, true
			}
			return StreamEvent{}, false, true
		}
		if su.StepType == "tool" {
			name := su.ToolName
			var params map[string]any
			var summary, output string
			if su.ToolInfo != nil {
				if name == "" {
					name = su.ToolInfo.Name
				}
				params = su.ToolInfo.Parameters
				summary = summarizeToolParams(params)
				if name == "invoke_subagent" {
					for _, value := range params {
						if value == "image-generator" {
							summary = "image-generator"
						}
					}
				}
				output = strings.TrimSpace(su.ToolInfo.Output)
			}
			if isSteelRichMCPCall(name, params) {
				return StreamEvent{}, false, true
			}
			if isChecklistToolName(name) {
				if block, ok := extractChecklistFromParams(name, params, nil); ok {
					return StreamEvent{
						RunID:          runID,
						Kind:           "checklist",
						StepIndex:      su.StepIndex,
						ConversationID: su.ConversationID,
						PartID:         "checklist",
						Checklist:      &block,
					}, true, true
				}
				return StreamEvent{}, false, true
			}
			if isNativeQuestionToolName(name) {
				callID := fmt.Sprintf("step-%d", su.StepIndex)
				if qBlock, ok := extractQuestionFromParams(callID, params, nil, su.State == "DONE"); ok {
					qKind := "question_request"
					if qBlock.Status != "pending" {
						qKind = "question_resolved"
					}
					return StreamEvent{
						RunID:          runID,
						Kind:           qKind,
						StepIndex:      su.StepIndex,
						ConversationID: su.ConversationID,
						PartID:         questionPartID(qBlock.QuestionID),
						Question:       &qBlock,
					}, true, true
				}
				return StreamEvent{}, false, true
			}
			kind := "tool_start"
			if su.State == "DONE" {
				kind = "tool_done"
			}
			return StreamEvent{
				RunID:           runID,
				Kind:            kind,
				StepIndex:       su.StepIndex,
				ConversationID:  su.ConversationID,
				ToolName:        name,
				ToolSummary:     summary,
				ToolOutput:      output,
				DurationSeconds: su.DurationSeconds,
			}, true, true
		}
		return StreamEvent{}, false, true

	case "result":
		if env.Result == nil {
			return StreamEvent{}, false, true
		}
		if strings.EqualFold(env.Result.Status, "ERROR") || strings.EqualFold(env.Result.Status, "FAILED") {
			return StreamEvent{
				RunID:          runID,
				Kind:           "error",
				ConversationID: env.Result.ConversationID,
				Error:          strings.TrimSpace(env.Result.Response),
			}, true, true
		}
		return StreamEvent{
			RunID:           runID,
			Kind:            "done",
			ConversationID:  env.Result.ConversationID,
			Delta:           env.Result.Response,
			DurationSeconds: env.Result.DurationSeconds,
		}, true, true
	}

	return StreamEvent{}, false, true
}

// summarizeToolParams pulls the most readable parameter (command, path, query, ticket/project fields) for a compact tool line.
func summarizeToolParams(params map[string]any) string {
	if len(params) == 0 {
		return ""
	}
	for _, key := range []string{"toolSummary", "command", "CommandLine", "file_path", "Path", "TargetFile", "SearchPath", "pattern", "query", "Query", "title", "name", "status", "ticket_id", "comment_id", "project_id", "folder"} {
		if v, ok := params[key]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	for _, v := range params {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// findProviderCommand returns the executable and any leading arguments needed to launch a provider CLI.
func findProviderCommand(providerID string) (string, []string, error) {
	if providerID == "cursor" {
		return findCursorCommand()
	}
	if providerID == "openai" {
		return findCodexCommand()
	}
	bin, err := findProviderBinary(providerID)
	return bin, nil, err
}

// findCursorCommand launches the Cursor CLI's bundled node.exe + index.js directly. The `agent` shim on Windows
// is a .cmd that re-enters PowerShell, which mangles multi-line prompts, so we bypass it when we can.
func findCursorCommand() (string, []string, error) {
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		versionsDir := filepath.Join(local, "cursor-agent", "versions")
		if entries, err := os.ReadDir(versionsDir); err == nil {
			// Version directories are date-prefixed (YYYY.MM.DD-...), so the lexically last one is the newest.
			for i := len(entries) - 1; i >= 0; i-- {
				if !entries[i].IsDir() {
					continue
				}
				dir := filepath.Join(versionsDir, entries[i].Name())
				node := filepath.Join(dir, "node.exe")
				index := filepath.Join(dir, "index.js")
				if _, err := os.Stat(node); err != nil {
					continue
				}
				if _, err := os.Stat(index); err != nil {
					continue
				}
				return node, []string{index}, nil
			}
		}
	}
	for _, name := range []string{"cursor-agent", "agent"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil, nil
		}
	}
	return "", nil, errors.New("cursor CLI (agent) not found; install it from cursor.com/cli")
}

// modelSupportsEffort reports whether the given provider model exposes any effort levels.
func (r *Runner) modelSupportsEffort(providerID, modelID string) bool {
	for _, p := range r.ListProviders() {
		if p.ID != providerID {
			continue
		}
		for _, m := range p.Models {
			if m.ID == modelID {
				return len(m.Efforts) > 0
			}
		}
	}
	return true
}

func findProviderBinary(providerID string) (string, error) {
	if providerID == "claude" {
		if path, err := exec.LookPath("claude"); err == nil {
			return path, nil
		}
		if home, err := os.UserHomeDir(); err == nil {
			candidate := filepath.Join(home, ".local", "bin", "claude"+exeSuffix)
			if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
				return candidate, nil
			}
		}
		return "", errors.New("claude CLI not found on PATH or in ~/.local/bin")
	}
	return findAgyBinary()
}

func findAgyBinary() (string, error) {
	if path, err := exec.LookPath("agy"); err == nil {
		return path, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidate := filepath.Join(home, ".gemini", "bin", "agy"+exeSuffix)
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("agy CLI not found on PATH or in ~/.gemini/bin")
}

func newRunID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

package store

import "errors"

var (
	ErrNotFound        = errors.New("not found")
	ErrInvalidInput    = errors.New("invalid input")
	ErrDuplicateFolder = errors.New("a project already occupies this folder")
)

type TicketStatus string

const (
	StatusTodo       TicketStatus = "todo"
	StatusBlocked    TicketStatus = "blocked"
	StatusInProgress TicketStatus = "in_progress"
	StatusCancelled  TicketStatus = "cancelled"
	StatusDone       TicketStatus = "done"
)

func (s TicketStatus) Valid() bool {
	switch s {
	case StatusTodo, StatusBlocked, StatusInProgress, StatusCancelled, StatusDone:
		return true
	default:
		return false
	}
}

type TicketImportance string

const (
	ImportanceValuable  TicketImportance = "valuable"
	ImportanceImportant TicketImportance = "important"
	ImportanceCrucial   TicketImportance = "crucial"
)

func (i TicketImportance) Valid() bool {
	switch i {
	case ImportanceValuable, ImportanceImportant, ImportanceCrucial:
		return true
	default:
		return false
	}
}

type TicketUrgency string

const (
	UrgencyLater    TicketUrgency = "later"
	UrgencyThisWeek TicketUrgency = "this_week"
	UrgencyToday    TicketUrgency = "today"
	UrgencyASAP     TicketUrgency = "asap"
)

func (u TicketUrgency) Valid() bool {
	switch u {
	case UrgencyLater, UrgencyThisWeek, UrgencyToday, UrgencyASAP:
		return true
	default:
		return false
	}
}

type Project struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Folder        string `json:"folder"`
	Description   string `json:"description"`
	Documentation string `json:"documentation"`
	Context       string `json:"context"`
	CreatedAt     string `json:"createdAt"`
	UpdatedAt     string `json:"updatedAt"`
}

type CreateProjectInput struct {
	Name          string `json:"name"`
	Folder        string `json:"folder"`
	Description   string `json:"description"`
	Documentation string `json:"documentation"`
	Context       string `json:"context"`
}

type UpdateProjectInput struct {
	Name          string `json:"name"`
	Folder        string `json:"folder"`
	Description   string `json:"description"`
	Documentation string `json:"documentation"`
	Context       string `json:"context"`
}

// Ticket represents either a top-level project task (ParentID == nil) or a flat leaf subtask (ParentID != nil).
// Subtasks cannot have subtasks of their own, direct prompts, or prompt history.
type Ticket struct {
	ID            string           `json:"id"`
	ProjectID     string           `json:"projectId"`
	ParentID      *string          `json:"parentId"`
	Title         string           `json:"title"`
	Status        TicketStatus     `json:"status"`
	Importance    TicketImportance `json:"importance"`
	Urgency       TicketUrgency    `json:"urgency"`
	Description   string           `json:"description"`
	Images        []ChatAttachment `json:"images,omitempty"`
	Documentation string           `json:"documentation"`
	Context       string           `json:"context"`
	CreatedAt     string           `json:"createdAt"`
	UpdatedAt     string           `json:"updatedAt"`
	ClosedAt      string           `json:"closedAt"`
}

type CreateTicketInput struct {
	ProjectID     string           `json:"projectId"`
	ParentID      *string          `json:"parentId"`
	Title         string           `json:"title"`
	Status        TicketStatus     `json:"status"`
	Importance    TicketImportance `json:"importance"`
	Urgency       TicketUrgency    `json:"urgency"`
	Description   string           `json:"description"`
	Images        []ChatAttachment `json:"images,omitempty"`
	Documentation string           `json:"documentation"`
	Context       string           `json:"context"`
}

type UpdateTicketInput struct {
	ParentID      *string          `json:"parentId"`
	Title         string           `json:"title"`
	Status        TicketStatus     `json:"status"`
	Importance    TicketImportance `json:"importance"`
	Urgency       TicketUrgency    `json:"urgency"`
	Description   string           `json:"description"`
	Images        []ChatAttachment `json:"images,omitempty"` // Omit to retain existing images; [] removes all.
	Documentation string           `json:"documentation"`
	Context       string           `json:"context"`
}

// PromptEntry stores one prompt interaction scoped strictly to either a project or a top-level ticket.
type PromptEntry struct {
	ID        string  `json:"id"`
	ProjectID *string `json:"projectId"`
	TicketID  *string `json:"ticketId"`
	Prompt    string  `json:"prompt"`
	Response  string  `json:"response"`
	CreatedAt string  `json:"createdAt"`
}

// ChatSummary represents one project-scoped chat session shown in global chat history.
type ChatSummary struct {
	ID             string `json:"id"`
	ProjectID      string `json:"projectId"`
	ConversationID string `json:"conversationId"`
	Title          string `json:"title"`
	ProviderID     string `json:"providerId"`
	ModelID        string `json:"modelId"`
	Effort         string `json:"effort"`
	WorkDir        string `json:"workDir"`
	Pinned         bool   `json:"pinned"`
	CreatedAt      string `json:"createdAt"`
	UpdatedAt      string `json:"updatedAt"`
}

// ChatAttachment describes a project-local file attached to a prompt or task description.
type ChatAttachment struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	FileName string `json:"fileName"`
	MimeType string `json:"mimeType"`
	URL      string `json:"url"`
}

// ChatMessageRecord stores one user or assistant message inside a chat session.
type ChatMessageRecord struct {
	ID              string  `json:"id"`
	ChatID          string  `json:"chatId"`
	Role            string  `json:"role"` // "user" | "assistant"
	Text            string  `json:"text"`
	Summary         string  `json:"summary,omitempty"`
	Thinking        string  `json:"thinking"`
	ToolsJSON       string  `json:"toolsJson"`
	PartsJSON       string  `json:"partsJson"`       // ordered text/thinking/tool timeline for assistant messages
	AttachmentsJSON string  `json:"attachmentsJson"` // JSON array of ChatAttachment for user messages
	ProviderID      string  `json:"providerId"`
	ModelName       string  `json:"modelName"`
	Effort          string  `json:"effort"`
	DurationSeconds float64 `json:"durationSeconds"`
	Error           string  `json:"error"`
	CreatedAt       string  `json:"createdAt"`
}

// PendingApproval represents a persisted, non-blocking user permission prompt attached to a chat.
type PendingApproval struct {
	ID           string `json:"id"`
	ChatID       string `json:"chatId"`
	MessageID    string `json:"messageId"`
	Action       string `json:"action"` // "move" | "delete" | "tool"
	TicketID     string `json:"ticketId"`
	TicketTitle  string `json:"ticketTitle"`
	TargetStatus string `json:"targetStatus"` // "done" | "cancelled" | ""
	Tool         string `json:"tool"`         // "computer" | "image" for action "tool"
	Reason       string `json:"reason"`       // why the agent asked for the tool
	CreatedAt    string `json:"createdAt"`
}

// PendingApprovalItem enriches a persisted pending approval with its parent chat and project metadata
// for display in the global notification center.
type PendingApprovalItem struct {
	ID           string `json:"id"`
	ChatID       string `json:"chatId"`
	ChatTitle    string `json:"chatTitle"`
	ProjectID    string `json:"projectId"`
	ProjectName  string `json:"projectName"`
	MessageID    string `json:"messageId"`
	Action       string `json:"action"` // "move" | "delete" | "tool"
	TicketID     string `json:"ticketId"`
	TicketTitle  string `json:"ticketTitle"`
	TargetStatus string `json:"targetStatus"` // "done" | "cancelled" | ""
	Tool         string `json:"tool"`
	Reason       string `json:"reason"`
	CreatedAt    string `json:"createdAt"`
}

// QueuedMessageRecord stores a follow-up prompt queued for a chat so it survives app restarts.
type QueuedMessageRecord struct {
	ID          string           `json:"id"`
	ChatID      string           `json:"chatId"`
	Text        string           `json:"text"`
	TicketIDs   []string         `json:"ticketIds"`
	Attachments []ChatAttachment `json:"attachments"`
	ProviderID  string           `json:"providerId"`
	ModelID     string           `json:"modelId"`
	ModelName   string           `json:"modelName"`
	Effort      string           `json:"effort"`
	CreatedAt   string           `json:"createdAt"`
}

// ChatDetail holds a chat session header, ordered messages, unanswered permission prompts, referenced tickets, and queued prompts.
type ChatDetail struct {
	Chat              ChatSummary           `json:"chat"`
	Messages          []ChatMessageRecord   `json:"messages"`
	PendingApprovals  []PendingApproval     `json:"pendingApprovals"`
	ReferencedTickets []Ticket              `json:"referencedTickets"`
	QueuedMessages    []QueuedMessageRecord `json:"queuedMessages"`
}

// ChatProviderSession tracks a single provider's native CLI conversation ID and last-seen message within a chat.
type ChatProviderSession struct {
	ChatID         string `json:"chatId"`
	ProviderID     string `json:"providerId"`
	ConversationID string `json:"conversationId"`
	LastMessageID  string `json:"lastMessageId"`
	UpdatedAt      string `json:"updatedAt"`
}

// ProjectChatGroup groups the most recent chats under a project ordered by recent activity.
type ProjectChatGroup struct {
	ProjectID     string        `json:"projectId"`
	ProjectName   string        `json:"projectName"`
	Chats         []ChatSummary `json:"chats"`
	TotalChats    int           `json:"totalChats"`
	UnpinnedCount int           `json:"unpinnedCount"`
}

// ChatSwitchItem is a lightweight chat header for the Ctrl+O quick switcher (title & metadata only, no message content).
type ChatSwitchItem struct {
	ID          string `json:"id"`
	ProjectID   string `json:"projectId"`
	ProjectName string `json:"projectName"`
	Title       string `json:"title"`
	ProviderID  string `json:"providerId"`
	Pinned      bool   `json:"pinned"`
	UpdatedAt   string `json:"updatedAt"`
}

// ChatContentSearchHit is one matching message snippet from searching across all chat threads
// (user prompts and assistant text replies only, excluding tool calls and thinking tokens).
type ChatContentSearchHit struct {
	ChatID      string `json:"chatId"`
	ChatTitle   string `json:"chatTitle"`
	ProjectID   string `json:"projectId"`
	ProjectName string `json:"projectName"`
	MessageID   string `json:"messageId"`
	Role        string `json:"role"` // "user" | "assistant"
	Snippet     string `json:"snippet"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}

// ModelConfig stores the overall default provider/model/effort and per-provider default models/efforts.
type ModelConfig struct {
	DefaultProviderID string            `json:"defaultProviderId"`
	DefaultModelID    string            `json:"defaultModelId"`
	DefaultEffort     string            `json:"defaultEffort"`
	ProviderDefaults  map[string]string `json:"providerDefaults"`
	ProviderEfforts   map[string]string `json:"providerEfforts"`

	// Missing preferences retain automatic titles using the overall default.
	DisableTitleGeneration bool   `json:"disableTitleGeneration,omitempty"`
	TitleProviderID        string `json:"titleProviderId,omitempty"`
	TitleModelID           string `json:"titleModelId,omitempty"`
	TitleEffort            string `json:"titleEffort,omitempty"`
}

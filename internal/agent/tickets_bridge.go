package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"steel/internal/store"
)

// startTicketBridge starts a loopback-only HTTP server so CLI agents can CRUD tickets
// and enqueue non-blocking, persisted approval prompts for done/cancelled/delete actions.
func (r *Runner) startTicketBridge() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", r.handleMCP)
	mux.HandleFunc("/mcp/computer", r.handleMCP)
	mux.HandleFunc("/hook/pre-tool", r.handleHookPreTool)
	mux.HandleFunc("/hook/post-tool", r.handleHookPostTool)
	mux.HandleFunc("/hook/claude", r.handleClaudeHook)
	mux.HandleFunc("/tickets", r.handleTicketsRoot)
	mux.HandleFunc("/tickets/", r.handleTicketByID)

	srv := &http.Server{Handler: mux}
	go func() {
		_ = srv.Serve(ln)
	}()

	return "http://" + ln.Addr().String(), nil
}

func (r *Runner) handleTicketsRoot(w http.ResponseWriter, req *http.Request) {
	projectID := strings.TrimSpace(req.Header.Get("X-Steel-Project"))
	if projectID == "" {
		projectID = strings.TrimSpace(req.URL.Query().Get("projectId"))
	}
	if projectID == "" {
		writeJSONError(w, http.StatusBadRequest, "missing X-Steel-Project header")
		return
	}

	switch req.Method {
	case http.MethodGet:
		tickets, err := r.store.ListProjectTickets(projectID)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, tickets)

	case http.MethodPost:
		var in store.CreateTicketInput
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		if strings.TrimSpace(in.ProjectID) == "" {
			in.ProjectID = projectID
		}
		if in.Status == "" {
			in.Status = store.StatusTodo
		}
		if in.Importance == "" {
			in.Importance = store.ImportanceValuable
		}
		if in.Urgency == "" {
			in.Urgency = store.UrgencyLater
		}
		created, err := r.store.CreateTicket(in)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		runID := strings.TrimSpace(req.Header.Get("X-Steel-Run"))
		chatID := strings.TrimSpace(req.Header.Get("X-Steel-Chat"))
		if chatID == "" && runID != "" {
			chatID = r.chatIDForRun(runID)
		}
		if chatID != "" {
			_ = r.store.AddChatTicket(chatID, created.ID)
		}
		r.send(StreamEvent{Kind: "tickets_changed"})
		writeJSON(w, http.StatusCreated, created)

	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (r *Runner) handleTicketByID(w http.ResponseWriter, req *http.Request) {
	id := strings.TrimPrefix(req.URL.Path, "/tickets/")
	id = strings.TrimSpace(id)
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "missing ticket id")
		return
	}

	runID := strings.TrimSpace(req.Header.Get("X-Steel-Run"))
	chatID := strings.TrimSpace(req.Header.Get("X-Steel-Chat"))
	if chatID == "" && runID != "" {
		chatID = r.chatIDForRun(runID)
	}

	switch req.Method {
	case http.MethodPatch, http.MethodPut:
		var patch struct {
			Title         *string                 `json:"title"`
			Status        *store.TicketStatus     `json:"status"`
			Importance    *store.TicketImportance `json:"importance"`
			Urgency       *store.TicketUrgency    `json:"urgency"`
			Description   *string                 `json:"description"`
			Documentation *string                 `json:"documentation"`
			ContextText   *string                 `json:"context"`
		}
		if err := json.NewDecoder(req.Body).Decode(&patch); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}

		current, err := r.store.GetTicket(id)
		if err != nil {
			writeJSONError(w, http.StatusNotFound, err.Error())
			return
		}

		in := store.UpdateTicketInput{
			ParentID:      current.ParentID,
			Title:         current.Title,
			Status:        current.Status,
			Importance:    current.Importance,
			Urgency:       current.Urgency,
			Description:   current.Description,
			Documentation: current.Documentation,
			Context:       current.Context,
		}
		if patch.Title != nil {
			in.Title = *patch.Title
		}
		if patch.Status != nil {
			in.Status = *patch.Status
		}
		if patch.Importance != nil {
			in.Importance = *patch.Importance
		}
		if patch.Urgency != nil {
			in.Urgency = *patch.Urgency
		}
		if patch.Description != nil {
			in.Description = *patch.Description
		}
		if patch.Documentation != nil {
			in.Documentation = *patch.Documentation
		}
		if patch.ContextText != nil {
			in.Context = *patch.ContextText
		}

		// Queue moving a ticket to done or cancelled as a non-blocking, persisted approval prompt in chat.
		if in.Status != current.Status && (in.Status == store.StatusDone || in.Status == store.StatusCancelled) {
			if chatID != "" {
				_ = r.store.AddChatTicket(chatID, current.ID)
			}
			approval, err := r.enqueueApproval(runID, chatID, "move", current.ID, current.Title, string(in.Status))
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusAccepted, map[string]any{
				"pendingApproval": true,
				"approvalId":      approval.ID,
				"ticketId":        current.ID,
				"targetStatus":    string(in.Status),
				"message":         "Approval prompt queued for user in chat (non-blocking).",
			})
			return
		}

		updated, err := r.store.UpdateTicket(id, in)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		if chatID != "" {
			_ = r.store.AddChatTicket(chatID, updated.ID)
		}
		r.send(StreamEvent{Kind: "tickets_changed"})
		writeJSON(w, http.StatusOK, updated)

	case http.MethodDelete:
		current, err := r.store.GetTicket(id)
		if err != nil {
			writeJSONError(w, http.StatusNotFound, err.Error())
			return
		}
		approval, err := r.enqueueApproval(runID, chatID, "delete", current.ID, current.Title, "")
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"pendingApproval": true,
			"approvalId":      approval.ID,
			"ticketId":        current.ID,
			"message":         "Delete approval prompt queued for user in chat (non-blocking).",
		})

	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (r *Runner) enqueueApproval(runID, chatID, action, ticketID, ticketTitle, targetStatus string) (store.PendingApproval, error) {
	return r.queueApproval(runID, store.PendingApproval{
		ChatID:       chatID,
		Action:       action,
		TicketID:     ticketID,
		TicketTitle:  ticketTitle,
		TargetStatus: targetStatus,
	})
}

// queueApproval persists a ticket or tool approval prompt and shows it in the chat and notification center.
func (r *Runner) queueApproval(runID string, approval store.PendingApproval) (store.PendingApproval, error) {
	approval.ID = newRunID()
	if r.store != nil && approval.ChatID != "" {
		saved, err := r.store.CreatePendingApproval(approval)
		if err != nil {
			return store.PendingApproval{}, err
		}
		approval = saved
	}

	r.send(StreamEvent{
		RunID:        runID,
		ChatID:       approval.ChatID,
		Kind:         "approval_request",
		ApprovalID:   approval.ID,
		Action:       approval.Action,
		TicketID:     approval.TicketID,
		TicketTitle:  approval.TicketTitle,
		TargetStatus: approval.TargetStatus,
		Tool:         approval.Tool,
		Reason:       approval.Reason,
	})

	return approval, nil
}

// ResolveApproval executes (when approved) and deletes a persisted approval prompt.
// Works even after the originating run has finished or after an app restart.
// Approved tool requests are continued by the UI, which owns the chat's run queue.
func (r *Runner) ResolveApproval(approvalID string, approved bool) error {
	if r.store == nil || strings.TrimSpace(approvalID) == "" {
		return nil
	}
	approval, err := r.store.GetPendingApproval(approvalID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}

	if approved && approval.Action != store.ApprovalActionTool {
		switch approval.Action {
		case "delete":
			if err := r.store.DeleteTicket(approval.TicketID); err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
		case "move":
			current, err := r.store.GetTicket(approval.TicketID)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
			if err == nil {
				_, err = r.store.UpdateTicket(current.ID, store.UpdateTicketInput{
					ParentID:      current.ParentID,
					Title:         current.Title,
					Status:        store.TicketStatus(approval.TargetStatus),
					Importance:    current.Importance,
					Urgency:       current.Urgency,
					Description:   current.Description,
					Documentation: current.Documentation,
					Context:       current.Context,
				})
				if err != nil {
					return err
				}
			}
		}
		r.send(StreamEvent{Kind: "tickets_changed"})
	}

	if err := r.store.DeletePendingApproval(approval.ID); err != nil {
		return err
	}
	r.send(StreamEvent{
		ChatID:     approval.ChatID,
		Kind:       "approval_resolved",
		ApprovalID: approval.ID,
		Action:     approval.Action,
		Tool:       approval.Tool,
		Reason:     approval.Reason,
		Approved:   approved,
	})
	return nil
}

func (r *Runner) ensureBridge() string {
	r.bridgeOnce.Do(func() {
		url, err := r.startTicketBridge()
		if err == nil {
			r.bridgeURL = url
		}
	})
	return r.bridgeURL
}

// Resolve once at dispatch so queued prompts use the same current task text and images.
func referencedTickets(st *store.Store, projectID string, ids []string) []store.Ticket {
	tickets := make([]store.Ticket, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if t, err := st.GetTicket(id); err == nil && t.ProjectID == projectID {
			tickets = append(tickets, t)
		}
	}
	return tickets
}

func buildTicketPromptPrefix(st *store.Store, projectID string, tickets []store.Ticket, bridgeURL, runID string, siblings ...ActiveThreadSnapshot) string {
	var b strings.Builder
	b.WriteString("[Steel Harness Context]\n")
	if strings.TrimSpace(projectID) != "" {
		b.WriteString(fmt.Sprintf("Active Project ID: %s\n", projectID))
	}
	if len(tickets) > 0 {
		b.WriteString("Referenced tickets:\n")
		for _, t := range tickets {
			b.WriteString(fmt.Sprintf("- ID: %s | Title: %s | Status: %s | Importance: %s | Urgency: %s", t.ID, t.Title, t.Status, t.Importance, t.Urgency))
			if strings.TrimSpace(t.Description) != "" {
				b.WriteString(fmt.Sprintf(" | Description: %s", strings.TrimSpace(t.Description)))
			}
			b.WriteString("\n")
		}
	}
	if len(siblings) > 0 {
		b.WriteString("Active Sibling Threads in this Project (hard pre-tool file locks are active — coordinate before overlapping edits):\n")
		for _, s := range siblings {
			title := s.ChatTitle
			if title == "" {
				title = s.ChatID
			}
			b.WriteString(fmt.Sprintf("- Thread %q (chat_id: %s, provider: %s %s)", title, s.ChatID, s.ProviderID, s.ModelName))
			if len(s.LockedFiles) > 0 {
				b.WriteString(fmt.Sprintf(" | locked files: %s", strings.Join(s.LockedFiles, ", ")))
			} else if len(s.RecentFiles) > 0 {
				b.WriteString(fmt.Sprintf(" | recent files: %s", strings.Join(s.RecentFiles[:min(len(s.RecentFiles), 5)], ", ")))
			}
			b.WriteString("\n")
		}
	}
	if bridgeURL != "" {
		var mainPageTitle string
		if st != nil && strings.TrimSpace(projectID) != "" {
			if pages, err := st.ListProjectPages(projectID); err == nil && len(pages) > 0 {
				titles := make([]string, 0, len(pages))
				for _, p := range pages {
					if p.IsIndex && mainPageTitle == "" {
						mainPageTitle = p.Title
					}
					titles = append(titles, p.Title)
				}
				if mainPageTitle != "" {
					b.WriteString(fmt.Sprintf("Main Project Context Page (CONTEXT.md): %s\n", mainPageTitle))
				}
				b.WriteString(fmt.Sprintf("Project Knowledge Pages: %s\n", strings.Join(titles, ", ")))
			}
			if openComments, err := st.CountOpenGitComments(projectID); err == nil && openComments > 0 {
				b.WriteString(fmt.Sprintf("Open Local Git Comments: %d (call list_git_comments to inspect and resolve_git_comment to resolve them when asked).\n", openComments))
			}
		}
		b.WriteString("Steel MCP Tools (server: steel — use these native MCP tool calls instead of shell/API calls):\n")
		b.WriteString("- Projects: list_projects, get_project, create_project, update_project\n")
		b.WriteString("- Knowledge Base Pages: list_project_pages, get_project_page, upsert_project_page, append_project_page, search_project_pages, delete_project_page\n")
		b.WriteString("- Tickets: list_tickets, get_ticket, create_ticket, update_ticket, delete_ticket\n")
		b.WriteString("- Git Comments (local, agent-only): list_git_comments, resolve_git_comment - inspect and resolve local PR-style inline git diff comments left by the user in the Git tab (never posted to GitHub PRs; resolving executes immediately without approval).\n")
		b.WriteString("- Multi-Thread & File Context: list_active_threads, get_thread_context, get_file_context, write_file_context, release_file_lock\n")
		b.WriteString("- Working Checklist: update_checklist — create or update the live \"WORKING ON\" progress checklist card in the Steel chat UI (use your native checklist tool such as update_steps / TodoWrite / updateTodos when available, or call update_checklist).\n")
		b.WriteString("- Interactive Questions: ask_user — whenever you need structured answers, clarifications, or multiple-choice decisions from the user, call ask_user (this renders an interactive question card in the Steel chat UI and waits for the user's response; prefer ask_user over CLI-native question tools).\n")
		b.WriteString("- File Context & Multi-Thread Rule: File writes and mutating shell commands are enforced by hard per-file write locks across concurrent threads. ALWAYS use native file edit tools (Edit/Write/StrReplace) to modify repository files — NEVER use shell commands like sed -i, perl -i, python, or redirection to edit repo files, as that bypasses per-file write locks. Before modifying a shared or unfamiliar file, call get_file_context (returns the last 5 one-line decisions; pass offset/limit only if you need older history). After making a meaningful decision or behavioral change in a file (NOT every tiny edit), record one concise 1-line decision via write_file_context. Use list_active_threads / get_thread_context to inspect sibling threads and release_file_lock if you finish with a shared file early.\n")
		b.WriteString("- Ticket Rules: When you start working on a ticket (if it is not already 'in_progress'), immediately move it to 'in_progress' by calling update_ticket with {\"ticket_id\":\"<id>\",\"status\":\"in_progress\"} (no approval required). Only move a ticket to 'done' when 100% sure the task is complete. Only move to 'cancelled' or call delete_ticket when the user directly asks. Moving to 'done', 'cancelled', or calling delete_ticket queues a non-blocking approval prompt for the user in chat.\n")
		b.WriteString("- Knowledge Base Rule: The project's main page acts as CONTEXT.md and is provided below on every thread; follow relevant [[Page Title]] links with get_project_page or search_project_pages when needed. Whenever you discover or learn something new and durable about the project (architecture, conventions, pitfalls, key workflows, decisions, or setup details), you MUST create or update the relevant project knowledge page using upsert_project_page or append_project_page, linking related pages from the main page with Obsidian [[Page Title]] syntax.\n")
	}
	b.WriteString("- Working Checklist Rule: For multi-step or non-trivial tasks (implementation work, refactors, debugging, investigations, or any task with 3+ concrete steps), create and maintain a live \"WORKING ON\" checklist card using your native checklist tool (update_steps, TodoWrite, TaskCreate/TaskUpdate, or updateTodos) or Steel's update_checklist MCP tool. Start with the current step marked in_progress and remaining steps pending, update as each step finishes, and mark all steps completed (or cancelled if dropped) before your final response. Skip the checklist for quick questions, brief explanations, or very simple straightforward 1–2 step tasks.\n")
	b.WriteString("[/Steel Harness Context]\n\n")
	return b.String()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

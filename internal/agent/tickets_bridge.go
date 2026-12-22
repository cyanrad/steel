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
		runID := strings.TrimSpace(req.Header.Get("X-Steel-Run"))
		if !r.toolsForRun(runID).createTicket {
			writeJSONError(w, http.StatusForbidden, "Ticket creation requires an explicit user request")
			return
		}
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

func buildTicketPromptPrefix(st *store.Store, projectID string, tickets []store.Ticket, includeComments bool, siblings ...ActiveThreadSnapshot) string {
	var b strings.Builder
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
		b.WriteString("Concurrent threads (respect file locks and use native edits):\n")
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
	if includeComments {
		if st != nil && strings.TrimSpace(projectID) != "" {
			if openComments, err := st.CountOpenGitComments(projectID); err == nil && openComments > 0 {
				b.WriteString(fmt.Sprintf("Open Local Git Comments: %d (call list_git_comments to inspect and resolve_git_comment to resolve them when asked).\n", openComments))
			}
		}
	}
	if b.Len() == 0 {
		return ""
	}
	b.WriteString("\n")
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

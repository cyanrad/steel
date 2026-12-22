package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"steel/internal/store"
)

const (
	// Keep inline provider handoff comfortably below Windows CreateProcessW's 32,767-char CLI limit.
	maxInlineHandoffChars = 12000
	maxToolOutputExcerpt  = 320
	maxMessageTextExcerpt = 2400
)

// resolveProviderHandoff determines the native CLI conversation ID (if any) for providerID inside chatID,
// and builds a handoff context prefix containing any prior turns and tool logs this provider has not seen yet.
func resolveProviderHandoff(st *store.Store, chatID, providerID, fallbackConvID string) (resumeConvID, handoffPrefix, attachmentsDir string) {
	if st == nil || strings.TrimSpace(chatID) == "" {
		return strings.TrimSpace(fallbackConvID), "", ""
	}

	if cid := store.CurrentProviderConversation(st, chatID, providerID); cid != "" {
		return cid, "", ""
	}

	detail, err := st.GetChat(chatID)
	if err != nil {
		return strings.TrimSpace(fallbackConvID), "", ""
	}
	prior := detail.Messages
	if len(prior) == 0 {
		if detail.Chat.ProviderID == providerID {
			if cid := strings.TrimSpace(detail.Chat.ConversationID); cid != "" {
				return cid, "", ""
			}
			return strings.TrimSpace(fallbackConvID), "", ""
		}
		return "", "", ""
	}

	writeOverflow := func(cid, full string) string {
		return writeHandoffOverflowFile(st.DataDir(), cid, full)
	}

	sess, found, err := st.GetChatProviderSession(chatID, providerID)
	if err == nil && found && strings.TrimSpace(sess.ConversationID) != "" {
		resumeConvID = strings.TrimSpace(sess.ConversationID)
		prior = messagesAfterID(prior, sess.LastMessageID)
		if len(prior) == 0 {
			return resumeConvID, "", ""
		}
	} else if !found && detail.Chat.ProviderID == providerID {
		// Legacy single-provider chats can still resume their saved session.
		if cid := strings.TrimSpace(detail.Chat.ConversationID); cid != "" {
			return cid, "", ""
		}
	}

	// A branch or rewind can keep the same provider but deliberately clear its
	// native session. Never resume a stale client ID instead of the kept history.
	for i, msg := range prior {
		if msg.Role != "user" || msg.AttachmentsJSON == "[]" {
			continue
		}
		var attachments []store.ChatAttachment
		if json.Unmarshal([]byte(msg.AttachmentsJSON), &attachments) != nil {
			continue
		}
		for _, att := range attachments {
			if path, err := st.ResolveChatAttachmentPath(detail.Chat.ProjectID, att.FileName); err == nil {
				attachmentsDir = st.ChatAttachmentsDir(detail.Chat.ProjectID)
				prior[i].Text += fmt.Sprintf("\n[Attachment: %s (%s)]", path, att.Name)
			}
		}
	}
	handoffPrefix = buildProviderHandoffPrefix(chatID, prior, resumeConvID != "", maxInlineHandoffChars, writeOverflow)
	return resumeConvID, handoffPrefix, attachmentsDir
}

func messagesAfterID(messages []store.ChatMessageRecord, lastID string) []store.ChatMessageRecord {
	lastID = strings.TrimSpace(lastID)
	if lastID == "" {
		return messages
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].ID == lastID {
			if i+1 >= len(messages) {
				return nil
			}
			return messages[i+1:]
		}
	}
	return messages
}

func buildProviderHandoffPrefix(
	chatID string,
	messages []store.ChatMessageRecord,
	isDelta bool,
	maxInlineChars int,
	writeOverflow func(chatID, full string) string,
) string {
	entries := make([]string, 0, len(messages))
	for _, m := range messages {
		if formatted := formatHandoffMessage(m); formatted != "" {
			entries = append(entries, formatted)
		}
	}
	if len(entries) == 0 {
		return ""
	}

	header := "[Steel Provider Handoff]\n" +
		"You are continuing an existing conversation in a new session. " +
		"Below are the prior user prompts, assistant replies, and tool/action logs. " +
		"Use this context to continue seamlessly without asking the user to repeat themselves.\n\n"
	if isDelta {
		header = "[Steel Provider Handoff — Activity Since Your Last Turn]\n" +
			"Another provider handled the turns below since your last reply in this thread. " +
			"Use this log to stay in sync and continue seamlessly.\n\n"
	}
	footer := "\n[/Steel Provider Handoff]\n\n"

	fullBody := strings.Join(entries, "\n\n")
	if maxInlineChars <= 0 || len(fullBody) <= maxInlineChars {
		return header + fullBody + footer
	}

	overflowPath := ""
	if writeOverflow != nil {
		overflowPath = writeOverflow(chatID, fullBody)
	}

	// Keep the first turn (initial goal) plus as many of the most recent turns as fit within the inline budget.
	omissionNote := "\n\n... [earlier turns omitted for length] ...\n\n"
	if overflowPath != "" {
		omissionNote = fmt.Sprintf("\n\n... [earlier turns omitted for length; full transcript saved at %s] ...\n\n", overflowPath)
	}

	var keptTail []string
	used := len(omissionNote)
	first := truncateMiddle(entries[0], maxInlineChars/4)
	used += len(first)

	for i := len(entries) - 1; i >= 1; i-- {
		entry := entries[i]
		if len(keptTail) == 0 && used+len(entry) > maxInlineChars {
			budget := maxInlineChars - used
			if budget > 200 {
				keptTail = append(keptTail, truncateMiddle(entry, budget))
			}
			break
		}
		if used+len(entry)+2 > maxInlineChars {
			break
		}
		keptTail = append(keptTail, entry)
		used += len(entry) + 2
	}

	// Reverse keptTail back into chronological order.
	for i, j := 0, len(keptTail)-1; i < j; i, j = i+1, j-1 {
		keptTail[i], keptTail[j] = keptTail[j], keptTail[i]
	}

	var b strings.Builder
	b.WriteString(header)
	b.WriteString(first)
	b.WriteString(omissionNote)
	b.WriteString(strings.Join(keptTail, "\n\n"))
	b.WriteString(footer)
	return b.String()
}

func formatHandoffMessage(m store.ChatMessageRecord) string {
	if m.Role == "user" {
		text := strings.TrimSpace(m.Text)
		if text == "" {
			return ""
		}
		return "[User]\n" + truncateMiddle(text, maxMessageTextExcerpt)
	}

	label := "Assistant"
	if m.ProviderID != "" || m.ModelName != "" {
		parts := make([]string, 0, 2)
		if m.ProviderID != "" {
			parts = append(parts, m.ProviderID)
		}
		if m.ModelName != "" {
			parts = append(parts, m.ModelName)
		}
		label = fmt.Sprintf("Assistant (%s)", strings.Join(parts, " / "))
	}

	var lines []string
	var parts []MessagePart
	if strings.TrimSpace(m.PartsJSON) != "" && m.PartsJSON != "[]" {
		_ = json.Unmarshal([]byte(m.PartsJSON), &parts)
	}

	var textBlocks []string
	if len(parts) > 0 {
		for _, p := range parts {
			switch p.Kind {
			case "tool":
				if p.Tool != nil {
					lines = append(lines, formatToolLine(*p.Tool))
				}
			case "text":
				if t := strings.TrimSpace(p.Text); t != "" {
					textBlocks = append(textBlocks, t)
				}
			}
		}
	} else {
		// Fallback for legacy messages that stored tools separately in ToolsJSON.
		if strings.TrimSpace(m.ToolsJSON) != "" && m.ToolsJSON != "[]" {
			var tools []ToolCall
			if err := json.Unmarshal([]byte(m.ToolsJSON), &tools); err == nil {
				for _, tc := range tools {
					lines = append(lines, formatToolLine(tc))
				}
			}
		}
	}

	replyText := strings.TrimSpace(strings.Join(textBlocks, "\n\n"))
	if replyText == "" {
		replyText = strings.TrimSpace(m.Text)
	}
	if replyText != "" {
		lines = append(lines, truncateMiddle(replyText, maxMessageTextExcerpt))
	}
	if errText := strings.TrimSpace(m.Error); errText != "" {
		lines = append(lines, fmt.Sprintf("[Run status: %s]", errText))
	}
	if len(lines) == 0 {
		return ""
	}
	return fmt.Sprintf("[%s]\n%s", label, strings.Join(lines, "\n"))
}

func formatToolLine(tc ToolCall) string {
	name := strings.TrimSpace(tc.Name)
	if name == "" {
		name = "tool"
	}
	summary := strings.TrimSpace(tc.Summary)
	var b strings.Builder
	b.WriteString("- Tool ")
	b.WriteString(name)
	if summary != "" {
		b.WriteString(": ")
		b.WriteString(truncateMiddle(summary, 220))
	}
	if out := compactWhitespaceLines(tc.Output); out != "" {
		b.WriteString(" => ")
		b.WriteString(truncateMiddle(out, maxToolOutputExcerpt))
	}
	return b.String()
}

func compactWhitespaceLines(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	fields := strings.Fields(trimmed)
	return strings.Join(fields, " ")
}

func truncateMiddle(s string, maxChars int) string {
	if maxChars <= 0 || len(s) <= maxChars {
		return s
	}
	if maxChars < 40 {
		return s[:maxChars]
	}
	head := (maxChars * 2) / 3
	tail := maxChars - head - 16
	if tail < 10 {
		return s[:maxChars-3] + "..."
	}
	return s[:head] + " ...[trimmed]... " + s[len(s)-tail:]
}

func writeHandoffOverflowFile(dataDir, chatID, full string) string {
	safeID := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, chatID)
	if safeID == "" {
		safeID = "chat"
	}
	baseDir := os.TempDir()
	if strings.TrimSpace(dataDir) != "" {
		handoffsDir := filepath.Join(dataDir, "handoffs")
		if err := os.MkdirAll(handoffsDir, 0o755); err == nil {
			baseDir = handoffsDir
		}
	}
	path := filepath.Join(baseDir, fmt.Sprintf("handoff-%s.md", safeID))
	if err := os.WriteFile(path, []byte(full), 0o600); err != nil {
		return ""
	}
	return path
}

const maxGlobalAgentsChars = 6000

// buildGlobalAgentsPrefix loads ~/.steel/AGENTS.md (when present and non-default) so global
// user rules apply across all providers and projects.
func buildGlobalAgentsPrefix(dataDir string) string {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		return ""
	}
	path := filepath.Join(dataDir, "AGENTS.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	content := strings.TrimSpace(stripHTMLComments(string(raw)))
	if content == "" || content == "# Steel Global Agent Instructions" {
		return ""
	}
	return fmt.Sprintf(
		"[Steel Global Instructions (%s)]\n%s\n[/Steel Global Instructions]\n\n",
		path,
		truncateMiddle(content, maxGlobalAgentsChars),
	)
}

func stripHTMLComments(s string) string {
	for {
		start := strings.Index(s, "<!--")
		if start < 0 {
			return s
		}
		end := strings.Index(s[start+4:], "-->")
		if end < 0 {
			return s[:start]
		}
		s = s[:start] + s[start+4+end+3:]
	}
}

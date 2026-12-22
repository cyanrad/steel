package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"steel/internal/store"
)

// Capability tools the user normally enables with a # mention. When a prompt needs one without
// mentioning it, the agent calls request_tool and Steel asks the user before enabling it.
const (
	toolComputer = "computer"
	toolImage    = "image"
)

var toolTokens = map[string]string{
	toolComputer: "#Computer",
	toolImage:    "#Image",
}

// runTools records which capability tools a run has and which provider runs it.
type runTools struct {
	providerID   string
	computer     bool
	image        bool
	createTicket bool
	tickets      bool
	projects     bool
	coordination bool
	checklist    bool
	gitComments  bool
}

// Only a direct instruction in this turn can enable creation. Attached tickets,
// history, and generated context never participate in this decision.
var ticketDirective = regexp.MustCompile(`^(?:(?:can|could|would|will) you |i (?:want|need) you to )?(?:please )?` +
	`(?:create|file|open|add|make|raise|log) (?:me |us )?(?:a |some |one |two |three |[0-9]+ )?(?:new )?` +
	`(?:(?:steel )?(?:tickets?|subtasks?)|steel tasks?)` +
	`(?:$|[.!?:,]| ["'“]| (?:for|about|to|called|named|titled|tracking|describing|covering|with|in|under|from|based on|out of|per|each)\b)`)
var ticketMention = regexp.MustCompile(`(?i)\b(?:tickets?|subtasks?|steel tasks?|kanban|backlog)\b`)

func toolsForPrompt(providerID, prompt string, linked, concurrent bool) runTools {
	p := strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	return runTools{
		providerID:   providerID,
		createTicket: ticketDirective.MatchString(p),
		tickets:      linked || ticketMention.MatchString(p),
		projects:     strings.Contains(p, "project"),
		coordination: concurrent || strings.Contains(p, "thread") || strings.Contains(p, "file context") || strings.Contains(p, "file lock"),
		checklist:    strings.Contains(p, "checklist"),
		gitComments:  strings.Contains(p, "comment") || strings.Contains(p, "feedback"),
	}
}

func (r *Runner) toolsForRun(runID string) runTools {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[runID].tools
}

// requestable lists the capabilities this run could still be granted, in display order.
func (t runTools) requestable() []string {
	var out []string
	if !t.computer {
		out = append(out, toolComputer)
	}
	if !t.image && nativeImageTools[t.providerID] != "" {
		out = append(out, toolImage)
	}
	return out
}

func buildToolAccessPromptPrefix(tools runTools) string {
	available := tools.requestable()
	if len(available) == 0 {
		return ""
	}
	descriptions := map[string]string{
		toolComputer: "#Computer (desktop control)",
		toolImage:    "#Image (" + nativeImageTools[tools.providerID] + ")",
	}
	var disabled []string
	for _, tool := range available {
		disabled = append(disabled, descriptions[tool])
	}
	return "Disabled: " + strings.Join(disabled, ", ") + ". If needed, call request_tool once and stop for approval. Never bypass.\n\n"
}

func requestToolMCPTool() mcpToolDef {
	return mcpToolDef{
		Name:        "request_tool",
		Description: "Ask the user to enable a capability that is off for this turn: 'computer' (#Computer desktop control) or 'image' (#Image generation). Shows a non-blocking approval card in the Steel chat. If the user approves, Steel continues this chat with the tool enabled, so end your turn after calling this.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"tool", "reason"},
			"properties": map[string]any{
				"tool": map[string]any{
					"type":        "string",
					"enum":        []string{toolComputer, toolImage},
					"description": "Capability to request.",
				},
				"reason": map[string]any{
					"type":        "string",
					"description": "One short sentence shown to the user, e.g. 'Minimize the File Explorer window'.",
				},
			},
		},
	}
}

func (r *Runner) executeRequestTool(rawArgs json.RawMessage, callCtx mcpCallContext) mcpToolResult {
	var args struct {
		Tool   string `json:"tool"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return mcpErrorResult("invalid arguments: " + err.Error())
	}
	tool := strings.ToLower(strings.TrimSpace(args.Tool))
	token := toolTokens[tool]
	if token == "" {
		return mcpErrorResult(fmt.Sprintf("unknown tool %q; use 'computer' or 'image'", args.Tool))
	}

	r.mu.Lock()
	run, ok := r.active[callCtx.runID]
	r.mu.Unlock()
	if !ok || run.chatID == "" {
		return mcpErrorResult("request_tool is only available inside an active Steel chat run")
	}
	switch {
	case tool == toolComputer && run.tools.computer, tool == toolImage && run.tools.image:
		return mcpErrorResult(token + " is already enabled for this turn. Use it directly.")
	case tool == toolImage && nativeImageTools[run.tools.providerID] == "":
		return mcpErrorResult("This provider has no built-in image generation. Tell the user to switch this chat to a provider that supports #Image.")
	}

	approval, err := r.queueApproval(callCtx.runID, store.PendingApproval{
		ChatID: run.chatID,
		Action: store.ApprovalActionTool,
		Tool:   tool,
		Reason: truncateSingleLine(args.Reason, 200),
	})
	if err != nil {
		return mcpErrorResult(err.Error())
	}
	return mcpJSONResult(map[string]any{
		"pendingApproval": true,
		"approvalId":      approval.ID,
		"tool":            tool,
		"message":         fmt.Sprintf("Asked the user to enable %s. End your turn now with one short sentence saying you are waiting for approval. If they approve, Steel continues this chat with %s enabled.", token, token),
	})
}

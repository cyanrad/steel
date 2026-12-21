package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"steel/internal/store"
)

const (
	mcpProtocolVersion = "2025-03-26"
	mcpServerName      = "steel"
	mcpServerVersion   = "1.0.0"
)

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type mcpCallContext struct {
	projectID    string
	runID        string
	chatID       string
	computerUse  bool
	computerOnly bool
}

type mcpContentItem struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

type mcpToolResult struct {
	Content []mcpContentItem `json:"content"`
	IsError bool             `json:"isError,omitempty"`
}

// handleMCP implements a Streamable HTTP JSON-RPC 2.0 MCP endpoint for Steel projects and tickets.
func (r *Runner) handleMCP(w http.ResponseWriter, req *http.Request) {
	switch req.Method {
	case http.MethodOptions:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodGet:
		// Streamable HTTP servers that do not offer an unsolicited SSE stream respond with 405.
		http.Error(w, "SSE stream not supported; use POST", http.StatusMethodNotAllowed)
		return
	case http.MethodPost:
		// handled below
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(io.LimitReader(req.Body, 4*1024*1024))
	if err != nil {
		writeJSON(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &jsonRPCError{Code: -32700, Message: "failed to read request body"},
		})
		return
	}

	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		writeJSON(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &jsonRPCError{Code: -32700, Message: "empty JSON-RPC payload"},
		})
		return
	}

	callCtx := r.extractMCPCallContext(req)
	sessionID := strings.TrimSpace(req.Header.Get("Mcp-Session-Id"))
	if sessionID == "" {
		if callCtx.runID != "" {
			sessionID = "steel-" + callCtx.runID
		} else {
			sessionID = "steel-" + newRunID()
		}
	}

	// Support JSON-RPC batch payloads as well as single requests.
	if strings.HasPrefix(trimmed, "[") {
		var batch []jsonRPCRequest
		if err := json.Unmarshal(body, &batch); err != nil {
			writeJSON(w, http.StatusOK, jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &jsonRPCError{Code: -32700, Message: "invalid JSON-RPC batch"},
			})
			return
		}
		responses := make([]jsonRPCResponse, 0, len(batch))
		for _, item := range batch {
			if resp, ok := r.dispatchMCPRequest(req.Context(), item, callCtx); ok {
				responses = append(responses, resp)
			}
		}
		w.Header().Set("Mcp-Session-Id", sessionID)
		if len(responses) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSON(w, http.StatusOK, responses)
		return
	}

	var rpcReq jsonRPCRequest
	if err := json.Unmarshal(body, &rpcReq); err != nil {
		writeJSON(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &jsonRPCError{Code: -32700, Message: "invalid JSON-RPC payload"},
		})
		return
	}

	w.Header().Set("Mcp-Session-Id", sessionID)
	resp, ok := r.dispatchMCPRequest(req.Context(), rpcReq, callCtx)
	if !ok {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (r *Runner) extractMCPCallContext(req *http.Request) mcpCallContext {
	projectID := strings.TrimSpace(req.Header.Get("X-Steel-Project"))
	if projectID == "" {
		projectID = strings.TrimSpace(req.URL.Query().Get("projectId"))
	}
	runID := strings.TrimSpace(req.Header.Get("X-Steel-Run"))
	if runID == "" {
		runID = strings.TrimSpace(req.URL.Query().Get("runId"))
	}
	chatID := strings.TrimSpace(req.Header.Get("X-Steel-Chat"))
	if chatID == "" {
		chatID = strings.TrimSpace(req.URL.Query().Get("chatId"))
	}
	if chatID == "" && runID != "" {
		chatID = r.chatIDForRun(runID)
	}
	computerOnly := strings.TrimRight(req.URL.Path, "/") == "/mcp/computer"
	computerFlag := strings.TrimSpace(req.Header.Get("X-Steel-Computer-Use"))
	if computerFlag == "" {
		computerFlag = strings.TrimSpace(req.URL.Query().Get("computerUse"))
	}
	computerUse := computerOnly || computerFlag == "1" || strings.EqualFold(computerFlag, "true") || (r.computer != nil && runID != "" && r.computer.IsRunActive(runID))
	return mcpCallContext{
		projectID:    projectID,
		runID:        runID,
		chatID:       chatID,
		computerUse:  computerUse,
		computerOnly: computerOnly,
	}
}

func isNotification(req jsonRPCRequest) bool {
	trimmed := strings.TrimSpace(string(req.ID))
	return trimmed == "" || trimmed == "null"
}

func (r *Runner) dispatchMCPRequest(ctx context.Context, req jsonRPCRequest, callCtx mcpCallContext) (jsonRPCResponse, bool) {
	if isNotification(req) || strings.HasPrefix(req.Method, "notifications/") {
		return jsonRPCResponse{}, false
	}

	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &params)
		version := strings.TrimSpace(params.ProtocolVersion)
		if version == "" {
			version = mcpProtocolVersion
		}
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": version,
				"capabilities": map[string]any{
					"tools": map[string]any{
						"listChanged": false,
					},
				},
				"serverInfo": map[string]any{
					"name":    mcpServerName,
					"version": mcpServerVersion,
				},
			},
		}, true

	case "ping":
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}, true

	case "tools/list":
		var tools []mcpToolDef
		if callCtx.computerOnly {
			tools = computerUseMCPTools()
		} else {
			tools = append(steelMCPTools(), requestToolMCPTool())
			if callCtx.computerUse {
				tools = append(tools, computerUseMCPTools()...)
			}
		}
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": tools,
			},
		}, true

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			return jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCError{Code: -32602, Message: "invalid tools/call params"},
			}, true
		}
		result := r.executeMCPTool(ctx, params.Name, params.Arguments, callCtx)
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  result,
		}, true

	default:
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)},
		}, true
	}
}

func steelMCPTools() []mcpToolDef {
	return []mcpToolDef{
		{
			Name:        "list_projects",
			Description: "List all Steel projects with their IDs, names, folders, descriptions, documentation, and context.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "get_project",
			Description: "Get details for a Steel project. Defaults to the current active project if project_id is omitted.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id": map[string]any{
						"type":        "string",
						"description": "Optional project ID; defaults to the current Steel project.",
					},
				},
			},
		},
		{
			Name:        "create_project",
			Description: "Create a new Steel project bound to a local folder.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name", "folder"},
				"properties": map[string]any{
					"name":          map[string]any{"type": "string", "description": "Display name for the project."},
					"folder":        map[string]any{"type": "string", "description": "Absolute path to an existing local folder."},
					"status":        map[string]any{"type": "string", "enum": []string{"indefinite", "todo", "blocked", "in_progress", "cancelled", "done"}, "description": "Project Kanban column (default: indefinite)."},
					"description":   map[string]any{"type": "string", "description": "Short project summary."},
					"documentation": map[string]any{"type": "string", "description": "Project documentation notes."},
					"context":       map[string]any{"type": "string", "description": "Additional project context for agents."},
				},
			},
		},
		{
			Name:        "update_project",
			Description: "Update fields on a Steel project (partial patch). Defaults to the current project if project_id is omitted.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id":    map[string]any{"type": "string", "description": "Optional project ID; defaults to the current Steel project."},
					"name":          map[string]any{"type": "string", "description": "Updated project name."},
					"folder":        map[string]any{"type": "string", "description": "Updated local folder path."},
					"status":        map[string]any{"type": "string", "enum": []string{"indefinite", "todo", "blocked", "in_progress", "cancelled", "done"}, "description": "Updated project Kanban status."},
					"description":   map[string]any{"type": "string", "description": "Updated project description."},
					"documentation": map[string]any{"type": "string", "description": "Updated project documentation."},
					"context":       map[string]any{"type": "string", "description": "Updated project context."},
				},
			},
		},
		{
			Name:        "get_project_diagram",
			Description: "Read the active project's high-level architecture graph, revision, and this run's changed paths and seq. Revision 0 means no diagram.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "review_project_diagram",
			Description: "Review the latest get_project_diagram snapshot. Supply unchanged=true for implementation-only edits OR graph with the complete minimally updated architecture. Preserve existing IDs. Cannot create diagrams.",
			InputSchema: diagramReviewSchema(),
		},
		{
			Name:        "list_project_pages",
			Description: "List all Obsidian-style markdown knowledge base pages for a project (defaults to the current active project).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id": map[string]any{"type": "string", "description": "Optional project ID; defaults to the current Steel project."},
				},
			},
		},
		{
			Name:        "get_project_page",
			Description: "Read a project knowledge base page by page_id or title/slug, returning its markdown content, outgoing [[wiki links]], and backlinks.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id": map[string]any{"type": "string", "description": "Optional project ID; defaults to the current Steel project."},
					"page_id":    map[string]any{"type": "string", "description": "Page ID (optional if title is provided)."},
					"title":      map[string]any{"type": "string", "description": "Page title or slug (optional if page_id is provided)."},
				},
			},
		},
		{
			Name:        "upsert_project_page",
			Description: "Create or update a markdown knowledge base page for the project. Use Obsidian [[Page Title]] links to connect related notes.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"title", "content"},
				"properties": map[string]any{
					"project_id": map[string]any{"type": "string", "description": "Optional project ID; defaults to the current Steel project."},
					"page_id":    map[string]any{"type": "string", "description": "Optional existing page ID when renaming or targeting by ID."},
					"title":      map[string]any{"type": "string", "description": "Page title (e.g. 'Architecture', 'Auth Flow')."},
					"content":    map[string]any{"type": "string", "description": "Full markdown content of the page."},
				},
			},
		},
		{
			Name:        "append_project_page",
			Description: "Append new markdown discoveries or notes to an existing project knowledge base page (or create it if it does not exist yet).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"title", "content"},
				"properties": map[string]any{
					"project_id": map[string]any{"type": "string", "description": "Optional project ID; defaults to the current Steel project."},
					"title":      map[string]any{"type": "string", "description": "Target page title, slug, or ID."},
					"content":    map[string]any{"type": "string", "description": "Markdown text to append to the page."},
				},
			},
		},
		{
			Name:        "search_project_pages",
			Description: "Search across all knowledge base page titles and markdown bodies in a project.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"query"},
				"properties": map[string]any{
					"project_id": map[string]any{"type": "string", "description": "Optional project ID; defaults to the current Steel project."},
					"query":      map[string]any{"type": "string", "description": "Case-insensitive search substring."},
				},
			},
		},
		{
			Name:        "delete_project_page",
			Description: "Delete a non-index knowledge base page by page_id or title.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id": map[string]any{"type": "string", "description": "Optional project ID; defaults to the current Steel project."},
					"page_id":    map[string]any{"type": "string", "description": "Page ID to delete (optional if title is provided)."},
					"title":      map[string]any{"type": "string", "description": "Page title or slug to delete (optional if page_id is provided)."},
				},
			},
		},
		{
			Name:        "list_tickets",
			Description: "List top-level Steel tickets (tasks) for a project, optionally filtered by status.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id": map[string]any{
						"type":        "string",
						"description": "Optional project ID; defaults to the current Steel project.",
					},
					"status": map[string]any{
						"type":        "string",
						"enum":        []string{"todo", "blocked", "in_progress", "cancelled", "done"},
						"description": "Optional status filter.",
					},
				},
			},
		},
		{
			Name:        "get_ticket",
			Description: "Get full task details and subtasks by ID. Inspect any images in imageContext using your Read tool.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"ticket_id"},
				"properties": map[string]any{
					"ticket_id": map[string]any{"type": "string", "description": "Ticket ID to fetch."},
				},
			},
		},
		{
			Name:        "create_ticket",
			Description: "Create a new Steel ticket (task) or subtask under the current project (or specified project_id).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"title"},
				"properties": map[string]any{
					"project_id":    map[string]any{"type": "string", "description": "Optional project ID; defaults to the current Steel project."},
					"parent_id":     map[string]any{"type": "string", "description": "Optional parent top-level ticket ID to create a subtask."},
					"title":         map[string]any{"type": "string", "description": "Concise task title."},
					"status":        map[string]any{"type": "string", "enum": []string{"todo", "blocked", "in_progress", "cancelled", "done"}, "description": "Initial status (default: todo)."},
					"importance":    map[string]any{"type": "string", "enum": []string{"valuable", "important", "crucial"}, "description": "Task importance (default: valuable)."},
					"urgency":       map[string]any{"type": "string", "enum": []string{"later", "this_week", "today", "asap"}, "description": "Task urgency (default: later)."},
					"description":   map[string]any{"type": "string", "description": "Detailed task description."},
					"documentation": map[string]any{"type": "string", "description": "Task documentation notes."},
					"context":       map[string]any{"type": "string", "description": "Additional task context."},
				},
			},
		},
		{
			Name:        "update_ticket",
			Description: "Update a Steel ticket (partial patch). Moving to in_progress/todo/blocked executes immediately. Moving to done or cancelled queues a non-blocking user approval prompt in chat.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"ticket_id"},
				"properties": map[string]any{
					"ticket_id":     map[string]any{"type": "string", "description": "ID of the ticket to update."},
					"title":         map[string]any{"type": "string", "description": "Updated ticket title."},
					"status":        map[string]any{"type": "string", "enum": []string{"todo", "blocked", "in_progress", "cancelled", "done"}, "description": "New ticket status."},
					"importance":    map[string]any{"type": "string", "enum": []string{"valuable", "important", "crucial"}, "description": "Updated importance."},
					"urgency":       map[string]any{"type": "string", "enum": []string{"later", "this_week", "today", "asap"}, "description": "Updated urgency."},
					"description":   map[string]any{"type": "string", "description": "Updated description."},
					"documentation": map[string]any{"type": "string", "description": "Updated documentation."},
					"context":       map[string]any{"type": "string", "description": "Updated context."},
				},
			},
		},
		{
			Name:        "delete_ticket",
			Description: "Request deletion of a Steel ticket. Queues a non-blocking delete approval prompt for the user in chat.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"ticket_id"},
				"properties": map[string]any{
					"ticket_id": map[string]any{"type": "string", "description": "ID of the ticket to delete."},
				},
			},
		},
		{
			Name:        "list_active_threads",
			Description: "List currently running agent threads in this project, including their chat IDs, linked tickets, hard-locked files, recent touched files, and latest tool activity.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id": map[string]any{
						"type":        "string",
						"description": "Optional project ID; defaults to the current Steel project.",
					},
				},
			},
		},
		{
			Name:        "get_thread_context",
			Description: "Inspect a sibling (active or recently finished) chat thread's live locks, touched files, linked tickets, recent file decisions, and condensed conversation summary.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"chat_id": map[string]any{
						"type":        "string",
						"description": "Target thread chat_id (from list_active_threads or a lock conflict message).",
					},
					"run_id": map[string]any{
						"type":        "string",
						"description": "Optional active run_id if chat_id is unknown.",
					},
				},
			},
		},
		{
			Name:        "get_file_context",
			Description: "Read the concise 1-line decision history and live lock status for a specific file. Returns only the last 5 decisions by default so context stays focused; pass offset/limit to inspect older entries if needed.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"file_path"},
				"properties": map[string]any{
					"project_id": map[string]any{
						"type":        "string",
						"description": "Optional project ID; defaults to the current Steel project.",
					},
					"file_path": map[string]any{
						"type":        "string",
						"description": "Repo-relative or absolute path to the file (e.g. 'internal/agent/agent.go').",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Max decisions to return (default: 5, max: 50).",
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Pagination offset from newest entry (default: 0; e.g. 5 fetches older entries 6..10).",
					},
				},
			},
		},
		{
			Name:        "write_file_context",
			Description: "Record a single concise 1-line decision explaining a meaningful architectural or behavioral change to a specific file. Only write for real decisions, not every tiny edit.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"file_path", "decision"},
				"properties": map[string]any{
					"project_id": map[string]any{
						"type":        "string",
						"description": "Optional project ID; defaults to the current Steel project.",
					},
					"file_path": map[string]any{
						"type":        "string",
						"description": "Repo-relative or absolute path to the file.",
					},
					"decision": map[string]any{
						"type":        "string",
						"description": "One concise single-line summary of the decision/change (max 240 chars).",
					},
				},
			},
		},
		{
			Name:        "release_file_lock",
			Description: "Release a hard file write lock held by the current thread early so sibling threads can edit the file. Omit file_path to release all file locks held by this thread.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"file_path": map[string]any{
						"type":        "string",
						"description": "Optional repo-relative or absolute path to release; omit to release all locks held by this run.",
					},
				},
			},
		},
		{
			Name:        "ask_user",
			Description: "Ask the user one or more structured questions in the Steel chat UI (with optional multiple-choice options and custom text input) and wait for their response.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"questions"},
				"properties": map[string]any{
					"title": map[string]any{
						"type":        "string",
						"description": "Optional short heading for the question card.",
					},
					"questions": map[string]any{
						"type":        "array",
						"minItems":    1,
						"description": "One or more questions to present to the user.",
						"items": map[string]any{
							"type":     "object",
							"required": []string{"id", "prompt"},
							"properties": map[string]any{
								"id":             map[string]any{"type": "string", "description": "Unique identifier for this question."},
								"prompt":         map[string]any{"type": "string", "description": "The question to display to the user."},
								"allow_multiple": map[string]any{"type": "boolean", "description": "If true, user may choose multiple options."},
								"options": map[string]any{
									"type":        "array",
									"description": "Optional selectable choices (the user can also enter a custom answer).",
									"items": map[string]any{
										"type":     "object",
										"required": []string{"id", "label"},
										"properties": map[string]any{
											"id":    map[string]any{"type": "string", "description": "Option identifier."},
											"label": map[string]any{"type": "string", "description": "Display text for this option."},
										},
									},
								},
							},
						},
					},
				},
			},
		},
		{
			Name:        "update_checklist",
			Description: "Create or update the live 'WORKING ON' progress checklist card in the Steel chat UI. Use for multi-step or non-trivial tasks when a native checklist tool is not used; skip for quick questions or simple 1-2 step tasks.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"items"},
				"properties": map[string]any{
					"title": map[string]any{
						"type":        "string",
						"description": "Optional short heading for the checklist card (defaults to 'WORKING ON').",
					},
					"merge": map[string]any{
						"type":        "boolean",
						"description": "If true, merge items by id/text into the existing checklist instead of replacing the entire list.",
					},
					"items": map[string]any{
						"type":        "array",
						"minItems":    1,
						"description": "Ordered checklist steps to show in the WORKING ON card.",
						"items": map[string]any{
							"type":     "object",
							"required": []string{"text", "status"},
							"properties": map[string]any{
								"id":          map[string]any{"type": "string", "description": "Optional stable step ID for merge updates."},
								"text":        map[string]any{"type": "string", "description": "Short imperative step description (e.g. 'Verify tests and typechecks pass')."},
								"active_form": map[string]any{"type": "string", "description": "Optional present-continuous label shown while in_progress."},
								"status": map[string]any{
									"type":        "string",
									"enum":        []string{"pending", "in_progress", "completed", "cancelled"},
									"description": "Current status of the step.",
								},
							},
						},
					},
				},
			},
		},
		{
			Name:        "list_git_comments",
			Description: "List local PR-style inline git review comments left by the user in the Steel Git tab (agent-only; never posted to GitHub PRs). Defaults to open comments for the current project.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id": map[string]any{
						"type":        "string",
						"description": "Optional project ID; defaults to the current Steel project.",
					},
					"status": map[string]any{
						"type":        "string",
						"enum":        []string{"open", "resolved", "all"},
						"description": "Filter by status (default: open).",
					},
					"file_path": map[string]any{
						"type":        "string",
						"description": "Optional repo-relative file path to filter comments to a single file.",
					},
					"pr_number": map[string]any{
						"type":        "integer",
						"description": "Optional PR number filter (0 = local Changes tab only, >0 = specific PR diff; omit to return all).",
					},
				},
			},
		},
		{
			Name:        "resolve_git_comment",
			Description: "Mark a local git review comment as resolved immediately (no approval required). Include a concise resolution_note describing what was done.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"comment_id"},
				"properties": map[string]any{
					"comment_id": map[string]any{
						"type":        "string",
						"description": "ID of the git comment returned by list_git_comments.",
					},
					"resolution_note": map[string]any{
						"type":        "string",
						"description": "Concise explanation of how the comment was addressed.",
					},
				},
			},
		},
	}
}

func mcpJSONResult(v any) mcpToolResult {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return mcpErrorResult(err.Error())
	}
	return mcpToolResult{
		Content: []mcpContentItem{{Type: "text", Text: string(b)}},
	}
}

func mcpErrorResult(msg string) mcpToolResult {
	return mcpToolResult{
		Content: []mcpContentItem{{Type: "text", Text: msg}},
		IsError: true,
	}
}

func (r *Runner) executeMCPTool(ctx context.Context, name string, rawArgs json.RawMessage, callCtx mcpCallContext) mcpToolResult {
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage("{}")
	}

	if isComputerUseToolName(name) {
		return r.executeComputerTool(ctx, name, rawArgs, callCtx)
	}

	if name == "request_tool" {
		return r.executeRequestTool(rawArgs, callCtx)
	}

	if name == "ask_user" {
		var rawMap map[string]any
		if err := json.Unmarshal(rawArgs, &rawMap); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		block, ok := extractQuestionFromParams("", rawMap, nil, false)
		if !ok || len(block.Questions) == 0 {
			return mcpErrorResult("ask_user requires at least one question with a non-empty prompt")
		}
		resolved := r.requestUserQuestion(ctx, callCtx, block)
		return mcpJSONResult(map[string]any{
			"questionId": resolved.QuestionID,
			"status":     resolved.Status,
			"answers":    resolved.Answers,
			"customText": resolved.CustomText,
		})
	}

	if name == "update_checklist" {
		var rawMap map[string]any
		if err := json.Unmarshal(rawArgs, &rawMap); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		block, ok := extractChecklistFromParams("update_checklist", rawMap, nil)
		if !ok || len(block.Items) == 0 {
			return mcpErrorResult("update_checklist requires a non-empty items array")
		}
		merged := r.updateRunChecklist(callCtx, block)
		done := 0
		active := 0
		for _, item := range merged.Items {
			if item.Status == "cancelled" {
				continue
			}
			active++
			if item.Status == "completed" {
				done++
			}
		}
		if active == 0 {
			active = len(merged.Items)
		}
		return mcpJSONResult(map[string]any{
			"title": merged.Title,
			"items": merged.Items,
			"done":  done,
			"total": active,
		})
	}

	if r.store == nil {
		return mcpErrorResult("steel store is not initialized")
	}

	switch name {
	case "list_projects":
		projects, err := r.store.ListProjects()
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		return mcpJSONResult(projects)

	case "get_project":
		var args struct {
			ProjectID string `json:"project_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		projectID := strings.TrimSpace(args.ProjectID)
		if projectID == "" {
			projectID = callCtx.projectID
		}
		if projectID == "" {
			return mcpErrorResult("project_id is required")
		}
		project, err := r.store.GetProject(projectID)
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		return mcpJSONResult(project)

	case "create_project":
		var args struct {
			Name          string              `json:"name"`
			Folder        string              `json:"folder"`
			Status        store.ProjectStatus `json:"status"`
			Description   string              `json:"description"`
			Documentation string              `json:"documentation"`
			Context       string              `json:"context"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		created, err := r.store.CreateProject(store.CreateProjectInput{
			Name:          args.Name,
			Folder:        args.Folder,
			Status:        args.Status,
			Description:   args.Description,
			Documentation: args.Documentation,
			Context:       args.Context,
		})
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		r.send(StreamEvent{Kind: "projects_changed"})
		return mcpJSONResult(created)

	case "update_project":
		var args struct {
			ProjectID     string               `json:"project_id"`
			Name          *string              `json:"name"`
			Folder        *string              `json:"folder"`
			Status        *store.ProjectStatus `json:"status"`
			Description   *string              `json:"description"`
			Documentation *string              `json:"documentation"`
			Context       *string              `json:"context"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		projectID := strings.TrimSpace(args.ProjectID)
		if projectID == "" {
			projectID = callCtx.projectID
		}
		if projectID == "" {
			return mcpErrorResult("project_id is required")
		}
		current, err := r.store.GetProject(projectID)
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		in := store.UpdateProjectInput{
			Name:          current.Name,
			Folder:        current.Folder,
			Status:        current.Status,
			Description:   current.Description,
			Documentation: current.Documentation,
			Context:       current.Context,
		}
		if args.Name != nil {
			in.Name = *args.Name
		}
		if args.Folder != nil {
			in.Folder = *args.Folder
		}
		if args.Status != nil {
			in.Status = *args.Status
		}
		if args.Description != nil {
			in.Description = *args.Description
		}
		if args.Documentation != nil {
			in.Documentation = *args.Documentation
		}
		if args.Context != nil {
			in.Context = *args.Context
		}
		updated, err := r.store.UpdateProject(projectID, in)
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		r.send(StreamEvent{Kind: "projects_changed"})
		return mcpJSONResult(updated)

	case "get_project_diagram", "review_project_diagram":
		return r.diagramTool(name, rawArgs, callCtx)

	case "list_project_pages":
		var args struct {
			ProjectID string `json:"project_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		projectID := strings.TrimSpace(args.ProjectID)
		if projectID == "" {
			projectID = callCtx.projectID
		}
		if projectID == "" {
			return mcpErrorResult("project_id is required")
		}
		pages, err := r.store.ListProjectPages(projectID)
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		type pageSummary struct {
			ID        string   `json:"id"`
			Slug      string   `json:"slug"`
			Title     string   `json:"title"`
			IsIndex   bool     `json:"isIndex"`
			Links     []string `json:"links"`
			UpdatedAt string   `json:"updatedAt"`
		}
		summaries := make([]pageSummary, 0, len(pages))
		for _, p := range pages {
			summaries = append(summaries, pageSummary{
				ID:        p.ID,
				Slug:      p.Slug,
				Title:     p.Title,
				IsIndex:   p.IsIndex,
				Links:     store.ExtractWikiLinks(p.Content),
				UpdatedAt: p.UpdatedAt,
			})
		}
		return mcpJSONResult(summaries)

	case "get_project_page":
		var args struct {
			ProjectID string `json:"project_id"`
			PageID    string `json:"page_id"`
			Title     string `json:"title"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		projectID := strings.TrimSpace(args.ProjectID)
		if projectID == "" {
			projectID = callCtx.projectID
		}
		var page store.ProjectPage
		var err error
		if strings.TrimSpace(args.PageID) != "" {
			page, err = r.store.GetProjectPage(strings.TrimSpace(args.PageID))
		} else {
			if projectID == "" {
				return mcpErrorResult("project_id is required when looking up by title")
			}
			title := strings.TrimSpace(args.Title)
			if title == "" {
				page, err = r.store.EnsureProjectIndexPage(projectID)
			} else {
				_, _ = r.store.EnsureProjectIndexPage(projectID)
				page, err = r.store.GetProjectPageByTitle(projectID, title)
			}
		}
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		backlinks, _ := r.store.ListProjectPageBacklinks(page.ProjectID, page.Title)
		backlinkTitles := make([]string, 0, len(backlinks))
		for _, b := range backlinks {
			backlinkTitles = append(backlinkTitles, b.Title)
		}
		return mcpJSONResult(map[string]any{
			"page":      page,
			"links":     store.ExtractWikiLinks(page.Content),
			"backlinks": backlinkTitles,
		})

	case "upsert_project_page":
		var args struct {
			ProjectID string `json:"project_id"`
			PageID    string `json:"page_id"`
			Title     string `json:"title"`
			Content   string `json:"content"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		projectID := strings.TrimSpace(args.ProjectID)
		if projectID == "" {
			projectID = callCtx.projectID
		}
		if projectID == "" {
			return mcpErrorResult("project_id is required")
		}
		saved, err := r.store.UpsertProjectPage(projectID, store.UpsertProjectPageInput{
			ID:      args.PageID,
			Title:   args.Title,
			Content: args.Content,
			Author:  "agent",
		})
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		r.send(StreamEvent{Kind: "pages_changed"})
		return mcpJSONResult(saved)

	case "append_project_page":
		var args struct {
			ProjectID string `json:"project_id"`
			Title     string `json:"title"`
			Content   string `json:"content"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		projectID := strings.TrimSpace(args.ProjectID)
		if projectID == "" {
			projectID = callCtx.projectID
		}
		if projectID == "" {
			return mcpErrorResult("project_id is required")
		}
		saved, err := r.store.AppendProjectPageWithAuthor(projectID, args.Title, args.Content, "agent")
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		r.send(StreamEvent{Kind: "pages_changed"})
		return mcpJSONResult(saved)

	case "search_project_pages":
		var args struct {
			ProjectID string `json:"project_id"`
			Query     string `json:"query"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		projectID := strings.TrimSpace(args.ProjectID)
		if projectID == "" {
			projectID = callCtx.projectID
		}
		if projectID == "" {
			return mcpErrorResult("project_id is required")
		}
		pages, err := r.store.SearchProjectPages(projectID, args.Query)
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		return mcpJSONResult(pages)

	case "delete_project_page":
		var args struct {
			ProjectID string `json:"project_id"`
			PageID    string `json:"page_id"`
			Title     string `json:"title"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		pageID := strings.TrimSpace(args.PageID)
		if pageID == "" {
			projectID := strings.TrimSpace(args.ProjectID)
			if projectID == "" {
				projectID = callCtx.projectID
			}
			if projectID == "" || strings.TrimSpace(args.Title) == "" {
				return mcpErrorResult("page_id or title is required")
			}
			p, err := r.store.GetProjectPageByTitle(projectID, args.Title)
			if err != nil {
				return mcpErrorResult(err.Error())
			}
			pageID = p.ID
		}
		if err := r.store.DeleteProjectPageWithAuthor(pageID, "agent"); err != nil {
			return mcpErrorResult(err.Error())
		}
		r.send(StreamEvent{Kind: "pages_changed"})
		return mcpJSONResult(map[string]any{"deleted": true, "pageId": pageID})

	case "list_tickets":
		var args struct {
			ProjectID string `json:"project_id"`
			Status    string `json:"status"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		projectID := strings.TrimSpace(args.ProjectID)
		if projectID == "" {
			projectID = callCtx.projectID
		}
		if projectID == "" {
			return mcpErrorResult("project_id is required")
		}
		tickets, err := r.store.ListProjectTickets(projectID)
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		statusFilter := strings.TrimSpace(args.Status)
		if statusFilter != "" {
			if !store.TicketStatus(statusFilter).Valid() {
				return mcpErrorResult(fmt.Sprintf("invalid status filter %q", statusFilter))
			}
			filtered := make([]store.Ticket, 0, len(tickets))
			for _, t := range tickets {
				if string(t.Status) == statusFilter {
					filtered = append(filtered, t)
				}
			}
			tickets = filtered
		}
		return mcpJSONResult(tickets)

	case "get_ticket":
		var args struct {
			TicketID string `json:"ticket_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		ticketID := strings.TrimSpace(args.TicketID)
		if ticketID == "" {
			return mcpErrorResult("ticket_id is required")
		}
		ticket, err := r.store.GetTicket(ticketID)
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		resp := map[string]any{"ticket": ticket}
		if len(ticket.Images) > 0 && ticket.ProjectID == callCtx.projectID {
			if prefix, _ := buildAttachmentsPromptPrefix(r.store, callCtx.projectID, nil, ticket); prefix != "" {
				resp["imageContext"] = prefix
			}
		}
		if ticket.ParentID == nil {
			if subtasks, err := r.store.ListSubtasks(ticket.ID); err == nil && len(subtasks) > 0 {
				resp["subtasks"] = subtasks
			}
		}
		return mcpJSONResult(resp)

	case "create_ticket":
		var args struct {
			ProjectID     string                 `json:"project_id"`
			ParentID      *string                `json:"parent_id"`
			Title         string                 `json:"title"`
			Status        store.TicketStatus     `json:"status"`
			Importance    store.TicketImportance `json:"importance"`
			Urgency       store.TicketUrgency    `json:"urgency"`
			Description   string                 `json:"description"`
			Documentation string                 `json:"documentation"`
			Context       string                 `json:"context"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		projectID := strings.TrimSpace(args.ProjectID)
		if projectID == "" {
			projectID = callCtx.projectID
		}
		if projectID == "" {
			return mcpErrorResult("project_id is required")
		}
		if args.Status == "" {
			args.Status = store.StatusTodo
		}
		if args.Importance == "" {
			args.Importance = store.ImportanceValuable
		}
		if args.Urgency == "" {
			args.Urgency = store.UrgencyLater
		}
		created, err := r.store.CreateTicket(store.CreateTicketInput{
			ProjectID:     projectID,
			ParentID:      args.ParentID,
			Title:         args.Title,
			Status:        args.Status,
			Importance:    args.Importance,
			Urgency:       args.Urgency,
			Description:   args.Description,
			Documentation: args.Documentation,
			Context:       args.Context,
		})
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		if callCtx.chatID != "" {
			_ = r.store.AddChatTicket(callCtx.chatID, created.ID)
		}
		r.send(StreamEvent{Kind: "tickets_changed"})
		return mcpJSONResult(created)

	case "update_ticket":
		var args struct {
			TicketID      string                  `json:"ticket_id"`
			Title         *string                 `json:"title"`
			Status        *store.TicketStatus     `json:"status"`
			Importance    *store.TicketImportance `json:"importance"`
			Urgency       *store.TicketUrgency    `json:"urgency"`
			Description   *string                 `json:"description"`
			Documentation *string                 `json:"documentation"`
			Context       *string                 `json:"context"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		ticketID := strings.TrimSpace(args.TicketID)
		if ticketID == "" {
			return mcpErrorResult("ticket_id is required")
		}
		current, err := r.store.GetTicket(ticketID)
		if err != nil {
			return mcpErrorResult(err.Error())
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
		nonStatusChanged := false
		if args.Title != nil && *args.Title != current.Title {
			in.Title = *args.Title
			nonStatusChanged = true
		}
		if args.Importance != nil && *args.Importance != current.Importance {
			in.Importance = *args.Importance
			nonStatusChanged = true
		}
		if args.Urgency != nil && *args.Urgency != current.Urgency {
			in.Urgency = *args.Urgency
			nonStatusChanged = true
		}
		if args.Description != nil && *args.Description != current.Description {
			in.Description = *args.Description
			nonStatusChanged = true
		}
		if args.Documentation != nil && *args.Documentation != current.Documentation {
			in.Documentation = *args.Documentation
			nonStatusChanged = true
		}
		if args.Context != nil && *args.Context != current.Context {
			in.Context = *args.Context
			nonStatusChanged = true
		}

		targetStatus := current.Status
		if args.Status != nil {
			targetStatus = *args.Status
		}

		// Queue moving a ticket to done or cancelled as a non-blocking, persisted approval prompt in chat.
		if targetStatus != current.Status && (targetStatus == store.StatusDone || targetStatus == store.StatusCancelled) {
			if nonStatusChanged {
				// Persist non-status field updates right away while keeping the current status until approved.
				if updated, err := r.store.UpdateTicket(ticketID, in); err != nil {
					return mcpErrorResult(err.Error())
				} else {
					current = updated
					r.send(StreamEvent{Kind: "tickets_changed"})
				}
			}
			if callCtx.chatID != "" {
				_ = r.store.AddChatTicket(callCtx.chatID, current.ID)
			}
			approval, err := r.enqueueApproval(callCtx.runID, callCtx.chatID, "move", current.ID, current.Title, string(targetStatus))
			if err != nil {
				return mcpErrorResult(err.Error())
			}
			return mcpJSONResult(map[string]any{
				"pendingApproval": true,
				"approvalId":      approval.ID,
				"ticketId":        current.ID,
				"targetStatus":    string(targetStatus),
				"message":         "Approval prompt queued for user in chat (non-blocking).",
			})
		}

		in.Status = targetStatus
		updated, err := r.store.UpdateTicket(ticketID, in)
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		if callCtx.chatID != "" {
			_ = r.store.AddChatTicket(callCtx.chatID, updated.ID)
		}
		r.send(StreamEvent{Kind: "tickets_changed"})
		return mcpJSONResult(updated)

	case "delete_ticket":
		var args struct {
			TicketID string `json:"ticket_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		ticketID := strings.TrimSpace(args.TicketID)
		if ticketID == "" {
			return mcpErrorResult("ticket_id is required")
		}
		current, err := r.store.GetTicket(ticketID)
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		approval, err := r.enqueueApproval(callCtx.runID, callCtx.chatID, "delete", current.ID, current.Title, "")
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		return mcpJSONResult(map[string]any{
			"pendingApproval": true,
			"approvalId":      approval.ID,
			"ticketId":        current.ID,
			"message":         "Delete approval prompt queued for user in chat (non-blocking).",
		})

	case "list_active_threads":
		var args struct {
			ProjectID string `json:"project_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		projectID := strings.TrimSpace(args.ProjectID)
		if projectID == "" {
			projectID = callCtx.projectID
		}
		threads := r.coordinator.ListActiveThreads(projectID, callCtx.runID)
		return mcpJSONResult(map[string]any{
			"projectId": projectID,
			"count":     len(threads),
			"threads":   threads,
		})

	case "get_thread_context":
		var args struct {
			ChatID string `json:"chat_id"`
			RunID  string `json:"run_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		targetChatID := strings.TrimSpace(args.ChatID)
		targetRunID := strings.TrimSpace(args.RunID)
		if targetChatID == "" && targetRunID == "" {
			return mcpErrorResult("chat_id or run_id is required")
		}

		live, isActive := r.coordinator.FindActiveThreadByChatOrRun(targetChatID, targetRunID)
		if targetChatID == "" && isActive {
			targetChatID = live.ChatID
		}

		resp := map[string]any{
			"isActive": isActive,
		}
		if isActive {
			resp["live"] = live
		}

		projectID := callCtx.projectID
		if isActive && live.ProjectID != "" {
			projectID = live.ProjectID
		}

		if targetChatID != "" {
			if detail, err := r.store.GetChat(targetChatID); err == nil {
				if projectID == "" {
					projectID = detail.Chat.ProjectID
				}
				resp["chat"] = map[string]any{
					"id":         detail.Chat.ID,
					"projectId":  detail.Chat.ProjectID,
					"title":      detail.Chat.Title,
					"providerId": detail.Chat.ProviderID,
					"modelId":    detail.Chat.ModelID,
					"updatedAt":  detail.Chat.UpdatedAt,
				}
				// Include the last 6 messages condensed so sibling threads get crisp context without bloat.
				msgs := detail.Messages
				if len(msgs) > 6 {
					msgs = msgs[len(msgs)-6:]
				}
				digest := make([]map[string]any, 0, len(msgs))
				for i, m := range msgs {
					excerpt := truncateSingleLine(m.Text, 320)
					if excerpt == "" && m.Error != "" {
						if isActive && i == len(msgs)-1 && m.Role == "assistant" && m.Error == interruptedRunError {
							excerpt = "(streaming in progress)"
						} else {
							excerpt = "[error] " + truncateSingleLine(m.Error, 160)
						}
					}
					digest = append(digest, map[string]any{
						"role":      m.Role,
						"excerpt":   excerpt,
						"createdAt": m.CreatedAt,
					})
				}
				resp["recentMessages"] = digest
			}
			if tickets, err := r.store.ListChatTickets(targetChatID); err == nil && len(tickets) > 0 {
				tSummaries := make([]map[string]any, 0, len(tickets))
				for _, t := range tickets {
					tSummaries = append(tSummaries, map[string]any{
						"id":     t.ID,
						"title":  t.Title,
						"status": t.Status,
					})
				}
				resp["tickets"] = tSummaries
			}
			if projectID != "" {
				if decisions, err := r.store.ListFileContextsByChat(projectID, targetChatID, 15); err == nil && len(decisions) > 0 {
					resp["fileDecisions"] = decisions
				}
			}
		}
		if !isActive && resp["chat"] == nil {
			return mcpErrorResult("thread not found for the given chat_id/run_id")
		}
		return mcpJSONResult(resp)

	case "get_file_context":
		var args struct {
			ProjectID string `json:"project_id"`
			FilePath  string `json:"file_path"`
			Limit     int    `json:"limit"`
			Offset    int    `json:"offset"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		projectID := strings.TrimSpace(args.ProjectID)
		if projectID == "" {
			projectID = callCtx.projectID
		}
		if projectID == "" {
			return mcpErrorResult("project_id is required")
		}
		page, err := r.store.ListFileContext(projectID, args.FilePath, args.Limit, args.Offset)
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		lockInfo := r.coordinator.FileLockInfo(projectID, r.projectFolderFor(projectID), page.FilePath)
		return mcpJSONResult(map[string]any{
			"filePath": page.FilePath,
			"entries":  page.Entries,
			"total":    page.Total,
			"limit":    page.Limit,
			"offset":   page.Offset,
			"hasMore":  page.HasMore,
			"lock":     lockInfo,
		})

	case "write_file_context":
		var args struct {
			ProjectID string `json:"project_id"`
			FilePath  string `json:"file_path"`
			Decision  string `json:"decision"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		projectID := strings.TrimSpace(args.ProjectID)
		if projectID == "" {
			projectID = callCtx.projectID
		}
		if projectID == "" {
			return mcpErrorResult("project_id is required")
		}
		entry, err := r.store.WriteFileContext(projectID, args.FilePath, callCtx.chatID, args.Decision)
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		if projectID == callCtx.projectID {
			r.noteDiagramEdit(projectID, callCtx.runID, map[string]any{"path": args.FilePath})
		}
		return mcpJSONResult(entry)

	case "release_file_lock":
		var args struct {
			FilePath string `json:"file_path"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		released := r.coordinator.ReleaseFileLocks(callCtx.runID, callCtx.projectID, r.projectFolderFor(callCtx.projectID), args.FilePath)
		return mcpJSONResult(map[string]any{
			"released": released,
		})

	case "list_git_comments":
		var args struct {
			ProjectID string `json:"project_id"`
			Status    string `json:"status"`
			FilePath  string `json:"file_path"`
			PRNumber  *int   `json:"pr_number"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		projectID := strings.TrimSpace(args.ProjectID)
		if projectID == "" {
			projectID = callCtx.projectID
		}
		if projectID == "" {
			return mcpErrorResult("project_id is required")
		}
		status := strings.TrimSpace(args.Status)
		if status == "" {
			status = string(store.GitCommentOpen)
		}
		comments, err := r.store.ListGitComments(projectID, status)
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		normFilterPath := ""
		if strings.TrimSpace(args.FilePath) != "" {
			normFilterPath = store.NormalizeFileContextPath(r.projectFolderFor(projectID), args.FilePath)
		}
		if normFilterPath != "" || args.PRNumber != nil {
			filtered := make([]store.GitComment, 0, len(comments))
			for _, c := range comments {
				if normFilterPath != "" && !strings.EqualFold(c.FilePath, normFilterPath) {
					continue
				}
				if args.PRNumber != nil && c.PRNumber != *args.PRNumber {
					continue
				}
				filtered = append(filtered, c)
			}
			comments = filtered
		}
		return mcpJSONResult(map[string]any{
			"projectId": projectID,
			"status":    status,
			"count":     len(comments),
			"comments":  comments,
		})

	case "resolve_git_comment":
		var args struct {
			CommentID      string `json:"comment_id"`
			ResolutionNote string `json:"resolution_note"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return mcpErrorResult("invalid arguments: " + err.Error())
		}
		commentID := strings.TrimSpace(args.CommentID)
		if commentID == "" {
			return mcpErrorResult("comment_id is required")
		}
		resolved, err := r.store.ResolveGitComment(commentID, args.ResolutionNote, "agent")
		if err != nil {
			return mcpErrorResult(err.Error())
		}
		r.send(StreamEvent{Kind: "git_comments_changed", ProjectID: resolved.ProjectID})
		return mcpJSONResult(resolved)

	default:
		return mcpErrorResult(fmt.Sprintf("unknown tool: %s", name))
	}
}

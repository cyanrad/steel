import type { EffortLevel } from '../bindings/steel/internal/agent/models.js';
import type { Ticket } from '../bindings/steel/internal/store/models.js';
import type { AgentStreamEvent } from './agentMeta.js';
import { normalizeApprovalAction, sameApprovalRequest, type ChatApproval } from './approvals.ts';
import type { ChatMessage } from './ChatFeed.svelte';
import { applyTimelineEvent } from './chatTimeline.ts';
import { dequeueNext, type QueuedMessage } from './messageQueue.ts';

export interface ChatSession {
  chatId: string;
  projectId: string;
  workDir?: string;
  conversationId: string;
  providerId: string;
  modelId: string;
  effort: EffortLevel;
  messages: ChatMessage[];
  pendingApprovals: ChatApproval[];
  referencedTickets: Ticket[];
  activeRunId: string | null;
  activeAssistantMsgId: string | null;
  starting: boolean;
  stopRequested?: boolean;
  pendingEvents: AgentStreamEvent[];
  messageQueue: QueuedMessage[];
  pendingEarlySend: QueuedMessage | null;
}

export const mergeReferencedTickets = (existing: Ticket[], incoming: Ticket[]): Ticket[] => {
  if (incoming.length === 0) return existing;
  const byId = new Map<string, Ticket>();
  const order: string[] = [];
  for (const t of existing) {
    byId.set(t.id, t);
    order.push(t.id);
  }
  for (const t of incoming) {
    if (!byId.has(t.id)) {
      order.push(t.id);
    }
    byId.set(t.id, t);
  }
  return order.map((id) => byId.get(id)!);
};

export const isSessionStreaming = (session: ChatSession | null | undefined): boolean =>
  Boolean(
    session &&
      (session.activeRunId !== null || session.activeAssistantMsgId !== null || session.starting),
  );

export const findSessionKeyForEvent = (
  sessions: Record<string, ChatSession>,
  ev: AgentStreamEvent,
): string | null => {
  const entries = Object.entries(sessions);

  // 1) Exact match by active runId.
  if (ev.runId) {
    for (const [key, s] of entries) {
      if (s.activeRunId === ev.runId) return key;
    }
  }

  // 2) Match by chatId (for early events or non-blocking approvals arriving after run end).
  if (ev.chatId) {
    if (sessions[ev.chatId]) return ev.chatId;
    for (const [key, s] of entries) {
      if (s.chatId === ev.chatId) return key;
    }
  }

  // 3) Fallback to a session currently awaiting StartProjectPrompt resolution.
  const startingKeys = entries
    .filter(([, s]) => s.starting && s.activeRunId === null)
    .map(([key]) => key);
  if (startingKeys.length === 1) {
    return startingKeys[0];
  }

  return null;
};

export interface ApplySessionEventResult {
  session: ChatSession;
  finished: boolean;
  nextDispatch: QueuedMessage | null;
}

const upsertApproval = (list: ChatApproval[], next: ChatApproval): ChatApproval[] => {
  const filtered = list.filter((a) => a.approvalId !== next.approvalId && !sameApprovalRequest(a, next));
  return [...filtered, next];
};

export const applyEventToSession = (
  session: ChatSession,
  ev: AgentStreamEvent,
): ApplySessionEventResult => {
  // Non-blocking approval prompts attach directly to the chat session even if the run has finished.
  if (ev.kind === 'approval_request') {
    const action = normalizeApprovalAction(ev.action);
    if (!ev.approvalId || !ev.action || (action === 'tool' ? !ev.tool : !ev.ticketId)) {
      return { session, finished: false, nextDispatch: null };
    }
    const nextApproval: ChatApproval = {
      approvalId: ev.approvalId,
      action,
      ticketId: ev.ticketId ?? '',
      ticketTitle: ev.ticketTitle || (action === 'tool' ? '' : 'Ticket'),
      targetStatus: ev.targetStatus,
      tool: ev.tool,
      reason: ev.reason,
    };
    return {
      session: {
        ...session,
        pendingApprovals: upsertApproval(session.pendingApprovals, nextApproval),
      },
      finished: false,
      nextDispatch: null,
    };
  }

  // Buffer early events arriving before StartProjectPrompt resolves activeRunId.
  if (!session.activeRunId) {
    if (session.starting && session.activeAssistantMsgId) {
      return {
        session: { ...session, pendingEvents: [...session.pendingEvents, ev] },
        finished: false,
        nextDispatch: null,
      };
    }
    return { session, finished: false, nextDispatch: null };
  }

  if (ev.runId && ev.runId !== session.activeRunId) {
    return { session, finished: false, nextDispatch: null };
  }

  const nextConversationId = ev.conversationId || session.conversationId;
  const msgId = session.activeAssistantMsgId;
  if (!msgId) {
    return {
      session:
        nextConversationId !== session.conversationId
          ? { ...session, conversationId: nextConversationId }
          : session,
      finished: false,
      nextDispatch: null,
    };
  }

  const nextMessages = session.messages.map((m) => {
    if (m.id !== msgId) return m;

    switch (ev.kind) {
      case 'image_generation':
        return ev.images?.length
          ? { ...m, generatingImage: false, attachments: ev.images }
          : { ...m, generatingImage: true };

      case 'thinking':
      case 'tool_start':
      case 'tool_done':
      case 'checklist':
      case 'question_request':
      case 'question_resolved':
        return { ...m, parts: applyTimelineEvent(m.parts ?? [], ev) };

      case 'text':
        return {
          ...m,
          text: m.text + (ev.delta ?? ''),
          parts: applyTimelineEvent(m.parts ?? [], ev),
        };

      case 'done':
        return {
          ...m,
          text: m.text.length > 0 ? m.text : ev.delta || '',
          parts: applyTimelineEvent(m.parts ?? [], ev),
          streaming: false,
          generatingImage: false,
          durationSeconds: ev.durationSeconds,
        };

      case 'error': {
        const nextParts = applyTimelineEvent(m.parts ?? [], ev);
        const hasOutput = m.text.trim().length > 0 || nextParts.length > 0 || Boolean(m.attachments?.length);
        const isSteerInterrupt = session.pendingEarlySend !== null && ev.error === 'Stopped';
        return {
          ...m,
          parts: nextParts,
          streaming: false,
          generatingImage: false,
          error: isSteerInterrupt && hasOutput ? undefined : ev.error || 'Agent run failed',
        };
      }

      default:
        return m;
    }
  });

  if (ev.kind === 'done' || ev.kind === 'error') {
    let nextDispatch: QueuedMessage | null = null;
    let nextQueue = session.messageQueue;
    let nextPendingEarly = session.pendingEarlySend;

    if (nextPendingEarly) {
      nextDispatch = nextPendingEarly;
      nextPendingEarly = null;
    } else if (ev.kind === 'done' && nextQueue.length > 0) {
      const dequeued = dequeueNext(nextQueue);
      nextDispatch = dequeued.next;
      nextQueue = dequeued.rest;
    }

    return {
      session: {
        ...session,
        conversationId: nextConversationId,
        messages: nextMessages,
        activeRunId: null,
        activeAssistantMsgId: null,
        starting: false,
        stopRequested: false,
        messageQueue: nextQueue,
        pendingEarlySend: nextPendingEarly,
      },
      finished: true,
      nextDispatch,
    };
  }

  return {
    session: {
      ...session,
      conversationId: nextConversationId,
      messages: nextMessages,
    },
    finished: false,
    nextDispatch: null,
  };
};

export interface CtrlCContext {
  active: boolean;
  streaming: boolean;
  modalOpen: boolean;
  hasTextSelection: boolean;
  ctrlKey: boolean;
  metaKey: boolean;
  altKey: boolean;
  shiftKey: boolean;
  key: string;
  repeat: boolean;
}

/** Returns true when pressing Ctrl+C on the Home view should cancel the active agent run instead of copying text. */
export const shouldCancelOnCtrlC = (ctx: CtrlCContext): boolean =>
  ctx.active &&
  ctx.streaming &&
  !ctx.modalOpen &&
  !ctx.hasTextSelection &&
  ctx.ctrlKey &&
  !ctx.metaKey &&
  !ctx.altKey &&
  !ctx.shiftKey &&
  !ctx.repeat &&
  ctx.key.toLowerCase() === 'c';

export interface GlobalNavShortcutContext {
  modalOpen: boolean;
  ctrlKey: boolean;
  metaKey: boolean;
  altKey: boolean;
  shiftKey: boolean;
  key: string;
  repeat: boolean;
}

export type CtrlHContext = GlobalNavShortcutContext;

const matchesNavShortcut = (ctx: GlobalNavShortcutContext, key: string): boolean =>
  !ctx.modalOpen &&
  (ctx.ctrlKey || ctx.metaKey) &&
  !ctx.altKey &&
  !ctx.shiftKey &&
  !ctx.repeat &&
  ctx.key.toLowerCase() === key;

// Tasks and Projects own their own Ctrl+N actions.
export const shouldStartChatOnCtrlN = (ctx: GlobalNavShortcutContext, view: string): boolean =>
  view !== 'tasks' && view !== 'projects' && matchesNavShortcut(ctx, 'n');

/** Returns true when pressing Ctrl+H (or Cmd+H) should navigate to the Home screen. */
export const shouldNavigateHomeOnCtrlH = (ctx: CtrlHContext): boolean => matchesNavShortcut(ctx, 'h');

/** Returns true when pressing Ctrl+T (or Cmd+T) should navigate to the Tasks (tickets) screen. */
export const shouldNavigateTasksOnCtrlT = (ctx: GlobalNavShortcutContext): boolean =>
  matchesNavShortcut(ctx, 't');

/** Returns true when pressing Ctrl+P (or Cmd+P) should navigate to the Projects screen. */
export const shouldNavigateProjectsOnCtrlP = (ctx: GlobalNavShortcutContext): boolean =>
  matchesNavShortcut(ctx, 'p');

export const dismissApprovalInSessions = (
  sessions: Record<string, ChatSession>,
  approvalId: string,
): Record<string, ChatSession> => {
  let changed = false;
  const next: Record<string, ChatSession> = {};
  for (const [key, session] of Object.entries(sessions)) {
    const filtered = session.pendingApprovals.filter((a) => a.approvalId !== approvalId);
    if (filtered.length !== session.pendingApprovals.length) {
      changed = true;
      next[key] = { ...session, pendingApprovals: filtered };
    } else {
      next[key] = session;
    }
  }
  return changed ? next : sessions;
};

export const runningChatIds = (sessions: Record<string, ChatSession>): string[] =>
  Object.values(sessions)
    .filter((s) => s.chatId !== '' && isSessionStreaming(s))
    .map((s) => s.chatId);

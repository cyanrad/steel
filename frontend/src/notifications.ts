import type { PendingApprovalItem } from '../bindings/steel/internal/store/models.js';
import type { AgentStreamEvent } from './agentMeta.ts';
import { normalizeApprovalAction, sameApprovalRequest, type ApprovalAction } from './approvals.ts';

export type NotificationKind = 'question' | 'approval' | 'done' | 'error';
export type NotificationTone = 'error' | 'action' | 'done' | 'none';

export interface NotificationChatMeta {
  chatTitle?: string;
  projectName?: string;
  /** True when the thread still has queued messages waiting to run after this turn. */
  hasQueuedMessages?: boolean;
}

export interface AppNotification {
  id: string;
  kind: NotificationKind;
  chatId: string;
  chatTitle: string;
  projectName: string;
  createdAt: number;
  read: boolean;
  // Question fields
  questionId?: string;
  title?: string;
  prompt?: string;
  // Approval fields
  approvalId?: string;
  action?: ApprovalAction;
  ticketId?: string;
  ticketTitle?: string;
  targetStatus?: string;
  tool?: string;
  reason?: string;
  // Done / error fields
  durationSeconds?: number;
  outputFile?: string;
  errorMessage?: string;
}

const MAX_PASSIVE_NOTIFICATIONS = 40;

export const isActionableNotification = (item: AppNotification): boolean =>
  item.kind === 'approval' || item.kind === 'question';

// A turn that ends by asking to finish a ticket or to enable a tool already has an
// actionable notification, so its plain "thread done" notification would be noise.
const supersedesDoneNotification = (n: { action?: string; targetStatus?: string }): boolean =>
  n.action === 'tool' || (n.action === 'move' && n.targetStatus === 'done');

// Home only forwards completion when the queue drains. Remember such requests
// until then, even if the user answers them or switches chats before completion.
export const shouldSkipNotification = (
  ev: AgentStreamEvent,
  visibleChatId: string | null,
  doneApprovalChats: Set<string>,
): boolean => {
  if (ev.kind === 'approval_resolved' || ev.kind === 'question_resolved') return false;
  const chatId = ev.chatId?.trim();
  if (!chatId) return false;
  if (ev.kind === 'approval_request' && ev.approvalId && supersedesDoneNotification(ev)) {
    doneApprovalChats.add(chatId);
  }
  if (ev.kind === 'done' || ev.kind === 'error') {
    const hadDoneRequest = doneApprovalChats.delete(chatId);
    if (ev.kind === 'done' && hadDoneRequest) return true;
  }
  return chatId === visibleChatId;
};

const trimPassive = (list: AppNotification[]): AppNotification[] => {
  let passiveSeen = 0;
  const out: AppNotification[] = [];
  for (const item of list) {
    if (isActionableNotification(item)) {
      out.push(item);
    } else if (passiveSeen < MAX_PASSIVE_NOTIFICATIONS) {
      passiveSeen += 1;
      out.push(item);
    }
  }
  return out;
};

/**
 * Applies one live agent stream event to the global notification feed:
 * - question_request -> adds/updates pending question notification
 * - question_resolved -> removes answered/skipped question notification
 * - approval_request -> adds/replaces pending ticket or tool approval notification
 * - approval_resolved -> removes resolved approval notification
 * - done -> adds thread completed notification
 * - error (excluding user-initiated "Stopped") -> adds thread error notification
 */
export const applyStreamEventToNotifications = (
  list: readonly AppNotification[],
  ev: AgentStreamEvent,
  meta: NotificationChatMeta = {},
  nowMs: number = Date.now(),
): AppNotification[] => {
  const chatId = (ev.chatId ?? '').trim();
  const chatTitle = (meta.chatTitle ?? '').trim();
  const projectName = (meta.projectName ?? '').trim();

  if (ev.kind === 'question_request' && ev.question?.questionId) {
    const q = ev.question;
    const id = `q:${q.questionId}`;
    const firstPrompt = q.questions?.[0]?.prompt?.trim() ?? '';
    const nextItem: AppNotification = {
      id,
      kind: 'question',
      chatId,
      chatTitle,
      projectName,
      createdAt: nowMs,
      read: false,
      questionId: q.questionId,
      title: q.title?.trim() || 'Agent question',
      prompt: firstPrompt,
    };
    const filtered = list.filter((n) => n.id !== id);
    return trimPassive([nextItem, ...filtered]);
  }

  if (ev.kind === 'question_resolved' && ev.question?.questionId) {
    const targetId = `q:${ev.question.questionId}`;
    if (!list.some((n) => n.id === targetId)) return [...list];
    return list.filter((n) => n.id !== targetId);
  }

  if (ev.kind === 'approval_request' && ev.approvalId) {
    const id = `a:${ev.approvalId}`;
    const action = normalizeApprovalAction(ev.action);
    const nextItem: AppNotification = {
      id,
      kind: 'approval',
      chatId,
      chatTitle,
      projectName,
      createdAt: nowMs,
      read: false,
      approvalId: ev.approvalId,
      action,
      ticketId: ev.ticketId ?? '',
      ticketTitle: ev.ticketTitle ?? (action === 'tool' ? '' : 'Ticket'),
      targetStatus: ev.targetStatus ?? '',
      tool: ev.tool,
      reason: ev.reason,
    };
    // Deduplicate identical pending requests (matches Store.CreatePendingApproval semantics).
    const filtered = list.filter(
      (n) =>
        n.id !== id &&
        !(
          n.kind === 'approval' &&
          n.chatId === chatId &&
          sameApprovalRequest(n, nextItem)
        ),
    );
    return trimPassive([nextItem, ...filtered]);
  }

  if (ev.kind === 'approval_resolved' && ev.approvalId) {
    const targetId = `a:${ev.approvalId}`;
    if (!list.some((n) => n.id === targetId)) return [...list];
    return list.filter((n) => n.id !== targetId);
  }

  if (ev.kind === 'done' && chatId) {
    // Also cover unresolved approvals restored from storage or earlier turns.
    if (meta.hasQueuedMessages || list.some((n) =>
      n.chatId === chatId && n.kind === 'approval' && supersedesDoneNotification(n)
    )) {
      return [...list];
    }
    const id = `d:${ev.runId || `${chatId}-${nowMs}`}`;
    const nextItem: AppNotification = {
      id,
      kind: 'done',
      chatId,
      chatTitle,
      projectName,
      createdAt: nowMs,
      read: false,
      durationSeconds: ev.durationSeconds,
      outputFile: ev.outputFile,
    };
    const filtered = list.filter((n) => n.id !== id);
    return trimPassive([nextItem, ...filtered]);
  }

  if (ev.kind === 'error' && chatId) {
    const errText = (ev.error ?? '').trim();
    if (!errText || errText === 'Stopped') return [...list];
    const id = `e:${ev.runId || `${chatId}-${nowMs}`}`;
    const nextItem: AppNotification = {
      id,
      kind: 'error',
      chatId,
      chatTitle,
      projectName,
      createdAt: nowMs,
      read: false,
      errorMessage: errText,
    };
    const filtered = list.filter((n) => n.id !== id);
    return trimPassive([nextItem, ...filtered]);
  }

  return [...list];
};

/** Merges persisted unanswered ticket and tool approvals from SQLite into the notification list. */
export const hydratePendingApprovalNotifications = (
  list: readonly AppNotification[],
  items: readonly PendingApprovalItem[],
): AppNotification[] => {
  const existingIds = new Set(list.map((n) => n.id));
  const additions: AppNotification[] = [];
  for (const item of items) {
    const id = `a:${item.id}`;
    if (existingIds.has(id)) continue;
    const parsedTs = Date.parse(item.createdAt);
    additions.push({
      id,
      kind: 'approval',
      chatId: item.chatId,
      chatTitle: item.chatTitle || '',
      projectName: item.projectName || '',
      createdAt: Number.isFinite(parsedTs) ? parsedTs : Date.now(),
      read: false,
      approvalId: item.id,
      action: normalizeApprovalAction(item.action),
      ticketId: item.ticketId,
      ticketTitle: item.ticketTitle || (item.action === 'tool' ? '' : 'Ticket'),
      targetStatus: item.targetStatus || '',
      tool: item.tool || undefined,
      reason: item.reason || undefined,
    });
  }
  if (additions.length === 0) return [...list];
  return trimPassive([...additions, ...list]);
};

export const removeApprovalNotification = (
  list: readonly AppNotification[],
  approvalId: string,
): AppNotification[] => list.filter((n) => n.id !== `a:${approvalId}`);

export const dismissNotification = (
  list: readonly AppNotification[],
  id: string,
): AppNotification[] => list.filter((n) => n.id !== id);

export const clearPassiveNotifications = (
  list: readonly AppNotification[],
): AppNotification[] => list.filter((n) => isActionableNotification(n));

export const markPassiveNotificationsRead = (
  list: readonly AppNotification[],
): AppNotification[] =>
  list.map((n) => (isActionableNotification(n) || n.read ? n : { ...n, read: true }));

export const enrichChatMetaInNotifications = (
  list: readonly AppNotification[],
  chatId: string,
  chatTitle: string,
  projectName: string,
): AppNotification[] => {
  let changed = false;
  const next = list.map((n) => {
    if (n.chatId !== chatId) return n;
    const nextTitle = chatTitle || n.chatTitle;
    const nextProject = projectName || n.projectName;
    if (nextTitle === n.chatTitle && nextProject === n.projectName) return n;
    changed = true;
    return { ...n, chatTitle: nextTitle, projectName: nextProject };
  });
  return changed ? next : [...list];
};

export const removeChatNotifications = (
  list: readonly AppNotification[],
  chatId: string,
): AppNotification[] => list.filter((n) => n.chatId !== chatId);

/**
 * Orders notifications for the panel: actionable items (questions & approvals) first,
 * followed by passive items (errors & completions), newest first within each group.
 */
export const sortNotificationsForDisplay = (
  list: readonly AppNotification[],
): AppNotification[] => {
  const actionable = list.filter(isActionableNotification).sort((a, b) => b.createdAt - a.createdAt);
  const passive = list.filter((n) => !isActionableNotification(n)).sort((a, b) => b.createdAt - a.createdAt);
  return [...actionable, ...passive];
};

export interface NotificationBadgeSummary {
  count: number;
  tone: NotificationTone;
}

/**
 * Computes the titlebar bell badge count and color tone:
 * - Count = all unresolved actionable items (questions + approvals) + all unread passive items (errors + completions).
 * - Tone priority = error (red) > action (amber) > done (green) > none.
 */
export const summarizeNotificationBadge = (
  list: readonly AppNotification[],
): NotificationBadgeSummary => {
  let count = 0;
  let hasUnreadError = false;
  let hasActionable = false;
  let hasUnreadDone = false;

  for (const item of list) {
    if (isActionableNotification(item)) {
      count += 1;
      hasActionable = true;
    } else if (!item.read) {
      count += 1;
      if (item.kind === 'error') hasUnreadError = true;
      else if (item.kind === 'done') hasUnreadDone = true;
    }
  }

  let tone: NotificationTone = 'none';
  if (hasUnreadError) tone = 'error';
  else if (hasActionable) tone = 'action';
  else if (hasUnreadDone) tone = 'done';

  return { count, tone };
};

/** Returns IDs of notifications newly created between `prev` and `next` (in `next` order). */
export const findNewNotificationIds = (
  prev: readonly AppNotification[],
  next: readonly AppNotification[],
): string[] => {
  const prevIds = new Set(prev.map((n) => n.id));
  const added: string[] = [];
  for (const item of next) {
    if (!prevIds.has(item.id)) {
      added.push(item.id);
    }
  }
  return added;
};

/** Default auto-dismiss duration for the top floating toast box by notification kind. */
export const notificationToastDurationMs = (kind: NotificationKind): number => {
  switch (kind) {
    case 'approval':
    case 'question':
      return 12_000;
    case 'error':
      return 9_000;
    case 'done':
    default:
      return 6_000;
  }
};

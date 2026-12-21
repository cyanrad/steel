import {
  applyStreamEventToNotifications,
  clearPassiveNotifications,
  dismissNotification,
  enrichChatMetaInNotifications,
  findNewNotificationIds,
  hydratePendingApprovalNotifications,
  markPassiveNotificationsRead,
  notificationToastDurationMs,
  removeChatNotifications,
  shouldSkipNotification,
  sortNotificationsForDisplay,
  summarizeNotificationBadge,
  type AppNotification,
} from './notifications.ts';

const eq = (actual: unknown, expected: unknown, label: string): void => {
  const a = JSON.stringify(actual);
  const e = JSON.stringify(expected);
  if (a !== e) throw new Error(`${label}: expected ${e}, got ${a}`);
};

// 1. Tracks question_request / question_resolved, approval_request / approval_resolved, done, and real errors (ignores Stopped).
{
  let list: AppNotification[] = [];

  list = applyStreamEventToNotifications(
    list,
    {
      runId: 'r-1',
      chatId: 'c-1',
      kind: 'question_request',
      question: {
        questionId: 'q-1',
        title: 'API design',
        questions: [{ id: 'q1', prompt: 'REST or GraphQL?' }],
        status: 'pending',
      },
    },
    { chatTitle: 'Auth refactor', projectName: 'Steel' },
    1000,
  );
  eq(list.length, 1, 'question notification created');
  eq(summarizeNotificationBadge(list), { count: 1, tone: 'action' }, 'question lights action tone');

  list = applyStreamEventToNotifications(
    list,
    {
      runId: 'r-1',
      chatId: 'c-1',
      kind: 'approval_request',
      approvalId: 'ap-1',
      action: 'move',
      ticketId: 't-1',
      ticketTitle: 'Build bell UI',
      targetStatus: 'done',
    },
    { chatTitle: 'Auth refactor', projectName: 'Steel' },
    2000,
  );
  eq(list.length, 2, 'approval notification added');
  eq(summarizeNotificationBadge(list), { count: 2, tone: 'action' }, '2 actionable items');

  // Stopped error is user-initiated cancel and must not trigger an error notification.
  list = applyStreamEventToNotifications(
    list,
    { runId: 'r-2', chatId: 'c-2', kind: 'error', error: 'Stopped' },
    {},
    2500,
  );
  eq(list.length, 2, 'Stopped error ignored');

  // Real error elevates tone to error (red).
  list = applyStreamEventToNotifications(
    list,
    { runId: 'r-3', chatId: 'c-2', kind: 'error', error: 'CLI exited with code 1' },
    { chatTitle: 'Migration', projectName: 'Steel' },
    3000,
  );
  eq(list.length, 3, 'real error added');
  eq(summarizeNotificationBadge(list), { count: 3, tone: 'error' }, 'unread error elevates badge to error tone');

  // Done event adds passive completion notification.
  list = applyStreamEventToNotifications(
    list,
    { runId: 'r-4', chatId: 'c-3', kind: 'done', durationSeconds: 12.4 },
    { chatTitle: 'Docs update', projectName: 'Steel' },
    4000,
  );
  eq(list.length, 4, 'done notification added');

  // Display ordering pins actionable items (approval, question) above passive items (done, error).
  const ordered = sortNotificationsForDisplay(list);
  eq(
    ordered.map((n) => n.kind),
    ['approval', 'question', 'done', 'error'],
    'actionable pinned above passive, newest first within each group',
  );

  // Opening panel marks passive items read, while actionable items keep badge count & tone alive.
  list = markPassiveNotificationsRead(list);
  eq(summarizeNotificationBadge(list), { count: 2, tone: 'action' }, 'only actionable items remain in badge after read');

  // Resolving question & approval clears them from list.
  list = applyStreamEventToNotifications(
    list,
    {
      runId: 'r-1',
      chatId: 'c-1',
      kind: 'question_resolved',
      question: { questionId: 'q-1', questions: [], status: 'answered' },
    },
    {},
    5000,
  );
  list = applyStreamEventToNotifications(
    list,
    { runId: '', chatId: 'c-1', kind: 'approval_resolved', approvalId: 'ap-1' },
    {},
    5001,
  );
  eq(summarizeNotificationBadge(list), { count: 0, tone: 'none' }, 'badge clears once all actionable resolved & passive read');

  // Clear passive wipes done/error items cleanly.
  list = clearPassiveNotifications(list);
  eq(list.length, 0, 'all passive notifications cleared');
}

// 2. Hydrates persisted approvals from SQLite, enriches chat metadata, and cleans up deleted chats.
{
  let list = hydratePendingApprovalNotifications([], [
    {
      id: 'ap-99',
      chatId: 'c-9',
      chatTitle: '',
      projectId: 'p-1',
      projectName: 'Steel',
      messageId: '',
      action: 'delete',
      ticketId: 't-9',
      ticketTitle: 'Old task',
      targetStatus: '',
      tool: '',
      reason: '',
      createdAt: '2026-12-11T08:00:00Z',
    },
  ]);
  eq(list.length, 1, 'hydrated 1 pending approval');
  eq([list[0].action, list[0].tool], ['delete', undefined], 'ticket approval keeps no tool');

  const tools = hydratePendingApprovalNotifications([], [
    {
      id: 'ap-tool', chatId: 'c-9', chatTitle: 'Desktop', projectId: 'p-1', projectName: 'Steel',
      messageId: '', action: 'tool', ticketId: '', ticketTitle: '', targetStatus: '',
      tool: 'computer', reason: 'Minimize Explorer', createdAt: '2026-12-11T08:00:00Z',
    },
  ]);
  eq(
    [tools[0].action, tools[0].tool, tools[0].reason, tools[0].ticketTitle],
    ['tool', 'computer', 'Minimize Explorer', ''],
    'hydrated tool approval',
  );

  list = enrichChatMetaInNotifications(list, 'c-9', 'Renamed chat', 'Steel');
  eq(list[0].chatTitle, 'Renamed chat', 'chat metadata enriched');

  list = applyStreamEventToNotifications(
    list,
    { runId: 'r-9', chatId: 'c-9', kind: 'done', durationSeconds: 5.1 },
    { chatTitle: 'Renamed chat', projectName: 'Steel' },
    9000,
  );
  list = dismissNotification(list, 'd:r-9');
  eq(list.length, 1, 'dismissNotification removes single item');

  list = removeChatNotifications(list, 'c-9');
  eq(list.length, 0, 'removeChatNotifications removes all items for deleted chat');
}

// 3. Unread done notification alone yields green "done" tone; suppressed while queued messages remain.
{
  const suppressed = applyStreamEventToNotifications(
    [],
    { runId: 'r-mid', chatId: 'c-1', kind: 'done', durationSeconds: 2.1 },
    { chatTitle: 'Queued chat', projectName: 'Steel', hasQueuedMessages: true },
    900,
  );
  eq(suppressed.length, 0, 'done event suppressed when queued messages remain');

  const list = applyStreamEventToNotifications(
    suppressed,
    { runId: 'r-done', chatId: 'c-1', kind: 'done', durationSeconds: 3.2 },
    { chatTitle: 'Quick fix', projectName: 'Steel', hasQueuedMessages: false },
    1000,
  );
  eq(summarizeNotificationBadge(list), { count: 1, tone: 'done' }, 'unread done notification uses done tone');
  eq(findNewNotificationIds(suppressed, list), ['d:r-done'], 'detects newly created notification id for top toast');
  eq(notificationToastDurationMs('done') < notificationToastDurationMs('approval'), true, 'actionable toasts stay visible longer than done');
}

// Only the visible thread is quiet. Resolution events must still clear older alerts.
{
  const chats = new Set<string>();
  const base = { chatId: 'current', runId: 'r1' };
  for (const kind of ['question_request', 'approval_request', 'error', 'done'] as const) {
    const event = { ...base, kind };
    eq(shouldSkipNotification(event, 'current', chats), true, `visible ${kind}`);
    eq(shouldSkipNotification(event, 'other', chats), false, `background ${kind}`);
    eq(shouldSkipNotification(event, null, chats), false, `away from Home ${kind}`);
  }
  for (const kind of ['question_resolved', 'approval_resolved'] as const) {
    eq(shouldSkipNotification({ ...base, kind }, 'current', chats), false, `still process ${kind}`);
  }
}

// A Done approval replaces the queue's completion alert, even after a quick answer.
{
  const chats = new Set<string>();
  const request = {
    chatId: 'c1', runId: 'r1', kind: 'approval_request', action: 'move',
    approvalId: 'a1', ticketId: 't1', targetStatus: 'done',
  } as const;
  const done = { chatId: 'c1', runId: 'r1', kind: 'done' } as const;
  eq(shouldSkipNotification(request, 'other', chats), false, 'show background approval');
  const pending = applyStreamEventToNotifications([], request);
  eq(applyStreamEventToNotifications(pending, done), pending, 'only pending approval in feed');
  eq(shouldSkipNotification({ ...done, chatId: 'c2' }, null, chats), false, 'other thread unaffected');
  const resolved = { ...request, kind: 'approval_resolved' } as const;
  eq(shouldSkipNotification(resolved, 'c1', chats), false, 'process quick answer');
  eq(shouldSkipNotification(done, null, chats), true, 'no second alert after answering');
  eq(shouldSkipNotification({ ...done, runId: 'r2' }, null, chats), false, 'later work can notify');

  eq(shouldSkipNotification(request, 'c1', chats), true, 'visible approval stays inline');
  eq(shouldSkipNotification({ ...done, runId: 'queued' }, 'other', chats), true, 'switch away before queue drains');
  shouldSkipNotification(request, null, chats);
  eq(shouldSkipNotification({ ...done, kind: 'error' }, null, chats), false, 'real failure still notifies');
  shouldSkipNotification({ ...request, targetStatus: 'cancelled' }, null, chats);
  eq(shouldSkipNotification(done, null, chats), false, 'cancel request does not mute completion');
}

// A tool request ends the agent's turn, so it replaces the completion alert and dedupes per tool.
{
  const chats = new Set<string>();
  const request = (approvalId: string, tool: string) =>
    ({ chatId: 'c1', runId: 'r1', kind: 'approval_request', action: 'tool', approvalId, tool, reason: 'Needs it' }) as const;
  const done = { chatId: 'c1', runId: 'r1', kind: 'done' } as const;

  eq(shouldSkipNotification(request('a1', 'computer'), 'other', chats), false, 'show background tool request');
  let list = applyStreamEventToNotifications([], request('a1', 'computer'));
  eq([list[0].action, list[0].tool, list[0].reason, list[0].ticketTitle], ['tool', 'computer', 'Needs it', ''], 'tool fields');
  list = applyStreamEventToNotifications(list, request('a2', 'computer'));
  eq(list.map((n) => n.id), ['a:a2'], 'repeat request for the same tool replaces the old one');
  list = applyStreamEventToNotifications(list, request('a3', 'image'));
  eq(list.map((n) => n.id), ['a:a3', 'a:a2'], 'different tools stack');
  eq(applyStreamEventToNotifications(list, done), list, 'pending tool request suppresses done');
  eq(shouldSkipNotification(done, null, chats), true, 'done after a tool request is muted');
}

// Each completion keeps its own destination through panel reads and chat renames.
{
  const base = { chatId: 'shared', kind: 'done' } as const;
  const first = applyStreamEventToNotifications([], { ...base, runId: 'one', outputFile: 'one.txt' });
  const both = applyStreamEventToNotifications(first, { ...base, runId: 'two', outputFile: 'two.txt' });
  const panel = enrichChatMetaInNotifications(markPassiveNotificationsRead(both), 'shared', 'Title', 'Project');
  eq(panel.map((item) => item.outputFile), ['two.txt', 'one.txt'], 'keep run-specific destinations');
  eq(dismissNotification(panel, 'd:one').map((item) => item.id), ['d:two'], 'only dismiss the selected completion');
  const failed = applyStreamEventToNotifications([], { ...base, kind: 'error', runId: 'three', error: 'failed', outputFile: 'unexpected' });
  eq(failed[0].outputFile, undefined, 'an error never links to a completion file');
}

console.log('notifications tests passed');

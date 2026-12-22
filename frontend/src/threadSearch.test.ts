import type { ChatSwitchItem } from '../bindings/steel/internal/store/models.js';
import {
  filterThreadsForQuickSwitch,
  scoreThreadTitleMatch,
  shouldCreateTicketOnCtrlShiftT,
  shouldOpenThreadSearchOnCtrlShiftF,
  shouldOpenThreadSwitcherOnCtrlO,
  splitSnippetHighlights,
} from './threadSearch.ts';

const eq = (actual: unknown, expected: unknown, label: string): void => {
  const a = JSON.stringify(actual);
  const e = JSON.stringify(expected);
  if (a !== e) throw new Error(`${label}: expected ${e}, got ${a}`);
};

const ok = (cond: boolean, label: string): void => {
  if (!cond) throw new Error(`assertion failed: ${label}`);
};

const mkThread = (id: string, title: string, projectName = 'Cardivore'): ChatSwitchItem => ({
  id,
  projectId: `p-${projectName.toLowerCase()}`,
  projectName,
  title,
  providerId: 'gemini',
  pinned: false,
  updatedAt: '2026-12-14T10:00:00Z',
});

// Shortcut triggers: Ctrl+Shift+F on Home only.
eq(
  shouldOpenThreadSearchOnCtrlShiftF({
    active: true,
    modalOpen: false,
    ctrlKey: true,
    metaKey: false,
    altKey: false,
    shiftKey: true,
    key: 'F',
    repeat: false,
  }),
  true,
  'Ctrl+Shift+F opens content search on Home',
);
eq(
  shouldOpenThreadSearchOnCtrlShiftF({
    active: true,
    modalOpen: false,
    ctrlKey: true,
    metaKey: false,
    altKey: false,
    shiftKey: false,
    key: 'f',
    repeat: false,
  }),
  false,
  'Plain Ctrl+F does not open all-threads search',
);
eq(
  shouldOpenThreadSearchOnCtrlShiftF({
    active: false,
    modalOpen: false,
    ctrlKey: true,
    metaKey: false,
    altKey: false,
    shiftKey: true,
    key: 'F',
    repeat: false,
  }),
  false,
  'Ctrl+Shift+F ignored when Home is not active',
);

// Shortcut triggers: Ctrl+Shift+T creates a ticket on Home only.
const ctrlShiftT = { active: true, modalOpen: false, ctrlKey: true, metaKey: false, altKey: false, shiftKey: true, key: 'T', repeat: false };
eq(shouldCreateTicketOnCtrlShiftT(ctrlShiftT), true, 'Ctrl+Shift+T opens create-ticket modal on Home');
eq(shouldCreateTicketOnCtrlShiftT({ ...ctrlShiftT, ctrlKey: false, metaKey: true }), true, 'Cmd+Shift+T opens create-ticket modal');
eq(shouldCreateTicketOnCtrlShiftT({ ...ctrlShiftT, shiftKey: false, key: 't' }), false, 'Plain Ctrl+T is left to Tasks navigation');
eq(shouldCreateTicketOnCtrlShiftT({ ...ctrlShiftT, active: false }), false, 'Ctrl+Shift+T ignored when Home is not active');
eq(shouldCreateTicketOnCtrlShiftT({ ...ctrlShiftT, modalOpen: true }), false, 'Ctrl+Shift+T ignored while a modal is open');
eq(shouldCreateTicketOnCtrlShiftT({ ...ctrlShiftT, altKey: true }), false, 'Ctrl+Alt+Shift+T ignored');
eq(shouldCreateTicketOnCtrlShiftT({ ...ctrlShiftT, repeat: true }), false, 'Held key does not reopen the modal');

// Shortcut triggers: Ctrl+O on Home only.
eq(
  shouldOpenThreadSwitcherOnCtrlO({
    active: true,
    modalOpen: false,
    ctrlKey: true,
    metaKey: false,
    altKey: false,
    shiftKey: false,
    key: 'o',
    repeat: false,
  }),
  true,
  'Ctrl+O opens thread quick switcher on Home',
);
eq(
  shouldOpenThreadSwitcherOnCtrlO({
    active: true,
    modalOpen: false,
    ctrlKey: true,
    metaKey: false,
    altKey: false,
    shiftKey: true,
    key: 'O',
    repeat: false,
  }),
  false,
  'Ctrl+Shift+O does not open thread quick switcher',
);
eq(
  shouldOpenThreadSwitcherOnCtrlO({
    active: false,
    modalOpen: false,
    ctrlKey: true,
    metaKey: false,
    altKey: false,
    shiftKey: false,
    key: 'o',
    repeat: false,
  }),
  false,
  'Ctrl+O ignored when Home is not active',
);

// Ctrl+O quick switcher: 5 most recent when query is empty.
const threads: ChatSwitchItem[] = [
  mkThread('1', 'Chat History', 'Alpha'),
  mkThread('2', 'Fix Auth Middleware', 'Beta'),
  mkThread('3', 'Diagram Layout', 'Cardivore'),
  mkThread('4', 'Git Worktree Support', 'Cardivore'),
  mkThread('5', 'Table Viewer XLSX', 'Delta'),
  mkThread('6', 'Auth Token Refresh', 'SecretProject'),
  mkThread('7', 'History Search Bar', 'Alpha'),
];

eq(
  filterThreadsForQuickSwitch(threads, '').map((t) => t.id),
  ['1', '2', '3', '4', '5'],
  'empty query returns exactly 5 most recent threads',
);

eq(
  filterThreadsForQuickSwitch(threads, '', 5, '1').map((t) => t.id),
  ['2', '3', '4', '5', '6'],
  'empty query excludes currently open thread and still returns 5 recent threads',
);

eq(
  filterThreadsForQuickSwitch(threads, 'auth', 5, '6').map((t) => t.id),
  ['2'],
  'title search excludes currently open thread',
);

// Title-only matching: never matches projectName.
eq(
  filterThreadsForQuickSwitch(threads, 'SecretProject').map((t) => t.id),
  [],
  'query matching only projectName returns no threads',
);

// Title ranking: prefix > substring > multi-token > fuzzy subsequence.
eq(
  filterThreadsForQuickSwitch(threads, 'auth').map((t) => t.id),
  ['6', '2'],
  'prefix match (Auth Token Refresh) ranks above substring match (Fix Auth Middleware)',
);

eq(
  filterThreadsForQuickSwitch(threads, 'history').map((t) => t.id),
  ['7', '1'],
  'prefix match (History Search Bar) ranks above substring match (Chat History)',
);

eq(
  filterThreadsForQuickSwitch(threads, 'xlsx table').map((t) => t.id),
  ['5'],
  'multi-token title match works regardless of word order',
);

ok(scoreThreadTitleMatch('Chat History', 'cht') !== null, 'fuzzy subsequence matches title');
eq(scoreThreadTitleMatch('Diagram Layout', 'zzz'), null, 'non-matching title returns null');

// Snippet highlight splitting.
eq(
  splitSnippetHighlights('Updated NebulaToken in nebulatoken.go', 'NebulaToken'),
  [
    { text: 'Updated ', match: false },
    { text: 'NebulaToken', match: true },
    { text: ' in ', match: false },
    { text: 'nebulatoken', match: true },
    { text: '.go', match: false },
  ],
  'case-insensitive snippet highlighting preserves original casing',
);

console.log('threadSearch.test.ts passed');

import type { ChatSwitchItem } from '../bindings/steel/internal/store/models.js';

export interface HomeShortcutContext {
  active: boolean;
  modalOpen: boolean;
  ctrlKey: boolean;
  metaKey: boolean;
  altKey: boolean;
  shiftKey: boolean;
  key: string;
  repeat: boolean;
}

/** Returns true when pressing Ctrl+Shift+F (or Cmd+Shift+F) on Home should open all-threads content search. */
export const shouldOpenThreadSearchOnCtrlShiftF = (ctx: HomeShortcutContext): boolean =>
  ctx.active &&
  !ctx.modalOpen &&
  (ctx.ctrlKey || ctx.metaKey) &&
  ctx.shiftKey &&
  !ctx.altKey &&
  !ctx.repeat &&
  ctx.key.toLowerCase() === 'f';

/** Returns true when pressing Ctrl+O (or Cmd+O) on Home should open the thread quick switcher. */
export const shouldOpenThreadSwitcherOnCtrlO = (ctx: HomeShortcutContext): boolean =>
  ctx.active &&
  !ctx.modalOpen &&
  (ctx.ctrlKey || ctx.metaKey) &&
  !ctx.shiftKey &&
  !ctx.altKey &&
  !ctx.repeat &&
  ctx.key.toLowerCase() === 'o';

/** Returns true when pressing Ctrl+Shift+T (or Cmd+Shift+T) on Home should open the create-ticket modal. */
export const shouldCreateTicketOnCtrlShiftT = (ctx: HomeShortcutContext): boolean =>
  ctx.active &&
  !ctx.modalOpen &&
  (ctx.ctrlKey || ctx.metaKey) &&
  ctx.shiftKey &&
  !ctx.altKey &&
  !ctx.repeat &&
  ctx.key.toLowerCase() === 't';

const isSubsequence = (needle: string, haystack: string): boolean => {
  let ni = 0;
  for (let hi = 0; hi < haystack.length && ni < needle.length; hi++) {
    if (haystack[hi] === needle[ni]) ni++;
  }
  return ni === needle.length;
};

/**
 * Scores a thread title against a user query for Ctrl+O quick switching.
 * Matches strictly on title (never project name or thread content).
 * Returns null if the title does not match.
 */
export const scoreThreadTitleMatch = (title: string, rawQuery: string): number | null => {
  const q = rawQuery.trim().toLowerCase();
  if (!q) return 0;
  const t = title.toLowerCase();
  if (!t) return null;

  if (t === q) return 4;
  if (t.startsWith(q)) return 3;
  if (t.includes(q)) return 2;

  const tokens = q.split(/\s+/).filter(Boolean);
  if (tokens.length > 1 && tokens.every((tok) => t.includes(tok))) {
    return 1;
  }

  const compact = q.replace(/\s+/g, '');
  if (compact.length > 0 && isSubsequence(compact, t)) {
    return 0;
  }

  return null;
};

/**
 * Filters and ranks threads for the Ctrl+O quick switcher:
 * - Excludes `excludeChatId` (the currently open thread) when provided.
 * - Empty query: returns the `recentLimit` (default 5) most recent other threads.
 * - Non-empty query: general title-only match ranked by match quality, preserving recency on ties.
 */
export const filterThreadsForQuickSwitch = (
  threads: readonly ChatSwitchItem[],
  query: string,
  recentLimit = 5,
  excludeChatId: string | null = null,
): ChatSwitchItem[] => {
  const candidates = excludeChatId ? threads.filter((t) => t.id !== excludeChatId) : threads;
  const trimmed = query.trim();
  if (!trimmed) {
    return candidates.slice(0, Math.max(0, recentLimit));
  }

  const scored: { item: ChatSwitchItem; score: number; index: number }[] = [];
  for (let i = 0; i < candidates.length; i++) {
    const item = candidates[i];
    const score = scoreThreadTitleMatch(item.title, trimmed);
    if (score !== null) {
      scored.push({ item, score, index: i });
    }
  }
  scored.sort((a, b) => b.score - a.score || a.index - b.index);
  return scored.map((entry) => entry.item);
};

export interface HighlightSegment {
  text: string;
  match: boolean;
}

/** Splits a search snippet into plain and highlighted segments for case-insensitive query matches. */
export const splitSnippetHighlights = (snippet: string, rawQuery: string): HighlightSegment[] => {
  const q = rawQuery.trim().replace(/\s+/g, ' ');
  if (!snippet || !q) {
    return snippet ? [{ text: snippet, match: false }] : [];
  }

  const lowerSnippet = snippet.toLowerCase();
  const lowerQuery = q.toLowerCase();
  const segments: HighlightSegment[] = [];
  let cursor = 0;

  while (cursor < snippet.length) {
    const idx = lowerSnippet.indexOf(lowerQuery, cursor);
    if (idx === -1) {
      segments.push({ text: snippet.slice(cursor), match: false });
      break;
    }
    if (idx > cursor) {
      segments.push({ text: snippet.slice(cursor, idx), match: false });
    }
    segments.push({ text: snippet.slice(idx, idx + q.length), match: true });
    cursor = idx + q.length;
  }

  return segments;
};

/** Formats an ISO timestamp into a compact relative age label for modal rows. */
export const formatShortAge = (iso: string, nowMs = Date.now()): string => {
  if (!iso) return '';
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return '';
  const diffSec = Math.max(0, Math.floor((nowMs - ts) / 1000));
  if (diffSec < 60) return 'now';
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay < 14) return `${diffDay}d`;
  const d = new Date(ts);
  return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
};

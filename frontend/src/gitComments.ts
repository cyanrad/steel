import type { DiffHunk, DiffLine, FileDiff } from '../bindings/steel/internal/git/models.js';
import type { GitComment } from '../bindings/steel/internal/store/models.js';

export type CommentSide = 'new' | 'old' | 'file';

export interface GitCommentDraft {
  filePath: string;
  side: CommentSide;
  startLine: number;
  endLine: number;
  lineContent: string;
  body: string;
}

export interface AnchoredFileComments {
  fileLevel: GitComment[];
  byLineKey: Record<string, GitComment[]>;
  outdated: GitComment[];
  openCount: number;
  totalCount: number;
}

export interface SelectedLineRange {
  side: 'new' | 'old';
  startLine: number;
  endLine: number;
  anchorIdx: number;
  lineContent: string;
  highlightedIndices: Set<number>;
}

export const normalizeCommentPath = (raw: string | undefined): string => {
  let s = (raw ?? '').trim().replace(/\\/g, '/');
  while (s.startsWith('./')) s = s.slice(2);
  while (s.endsWith('/')) s = s.slice(0, -1);
  return s;
};

export const sameCommentPath = (a: string | undefined, b: string | undefined): boolean => {
  const na = normalizeCommentPath(a).toLowerCase();
  const nb = normalizeCommentPath(b).toLowerCase();
  return na !== '' && na === nb;
};

const normalizeDir = (raw: string | undefined): string =>
  (raw ?? '').trim().replace(/[\\/]+$/, '').replace(/\\/g, '/').toLowerCase();

export const sameWorkDir = (
  commentWorkDir: string | undefined,
  activeWorkDir: string | undefined,
  projectFolder: string | undefined,
): boolean => {
  const root = normalizeDir(projectFolder);
  const normA = normalizeDir(commentWorkDir);
  const normB = normalizeDir(activeWorkDir);
  const effA = normA === '' || (root !== '' && normA === root) ? '' : normA;
  const effB = normB === '' || (root !== '' && normB === root) ? '' : normB;
  return effA === effB;
};

export const lineAnchorKey = (hunkIndex: number, lineIndex: number): string =>
  `${hunkIndex}:${lineIndex}`;

export const diffLineSideAndNumber = (
  line: Pick<DiffLine, 'kind' | 'oldLine' | 'newLine'>,
): { side: 'new' | 'old'; lineNumber: number } | null => {
  if (line.kind === 'meta') return null;
  if (line.kind === 'del') {
    return line.oldLine > 0 ? { side: 'old', lineNumber: line.oldLine } : null;
  }
  return line.newLine > 0 ? { side: 'new', lineNumber: line.newLine } : null;
};

export const formatCommentAnchor = (
  c: { side: string; startLine: number; endLine: number },
): string => {
  const start = c.startLine ?? 0;
  const end = c.endLine || start;
  if (c.side === 'file' || start <= 0) return 'FILE';
  const prefix = c.side === 'old' ? 'OLD ' : '';
  return start === end ? `${prefix}L${start}` : `${prefix}L${start}-${end}`;
};

export const anchorCommentsToFileDiff = (
  diff: Pick<FileDiff, 'path' | 'oldPath' | 'hunks'>,
  comments: readonly GitComment[],
): AnchoredFileComments => {
  const fileLevel: GitComment[] = [];
  const byLineKey: Record<string, GitComment[]> = {};
  const outdated: GitComment[] = [];
  let openCount = 0;
  let totalCount = 0;

  const hunks = diff.hunks ?? [];

  for (const c of comments) {
    const matchesFile =
      sameCommentPath(c.filePath, diff.path) ||
      (Boolean(diff.oldPath) && sameCommentPath(c.filePath, diff.oldPath));
    if (!matchesFile) continue;

    totalCount += 1;
    if (c.status === 'open') openCount += 1;

    const targetLine = c.endLine > 0 ? c.endLine : c.startLine;
    if (c.side === 'file' || targetLine <= 0) {
      fileLevel.push(c);
      continue;
    }

    let matchedKey: string | null = null;
    if (c.side === 'old') {
      // Prefer exact deleted line match, fallback to context line sharing that oldLine number.
      let fallbackKey: string | null = null;
      for (let hIdx = 0; hIdx < hunks.length && !matchedKey; hIdx += 1) {
        const lines = hunks[hIdx].lines ?? [];
        for (let lIdx = 0; lIdx < lines.length; lIdx += 1) {
          const ln = lines[lIdx];
          if (ln.kind === 'del' && ln.oldLine === targetLine) {
            matchedKey = lineAnchorKey(hIdx, lIdx);
            break;
          }
          if (!fallbackKey && ln.kind !== 'meta' && ln.oldLine === targetLine) {
            fallbackKey = lineAnchorKey(hIdx, lIdx);
          }
        }
      }
      if (!matchedKey) matchedKey = fallbackKey;
    } else {
      for (let hIdx = 0; hIdx < hunks.length && !matchedKey; hIdx += 1) {
        const lines = hunks[hIdx].lines ?? [];
        for (let lIdx = 0; lIdx < lines.length; lIdx += 1) {
          const ln = lines[lIdx];
          if ((ln.kind === 'add' || ln.kind === 'context') && ln.newLine === targetLine) {
            matchedKey = lineAnchorKey(hIdx, lIdx);
            break;
          }
        }
      }
    }

    if (matchedKey) {
      (byLineKey[matchedKey] ??= []).push(c);
    } else {
      outdated.push(c);
    }
  }

  return { fileLevel, byLineKey, outdated, openCount, totalCount };
};

export const collectSelectedRange = (
  hunk: Pick<DiffHunk, 'lines'>,
  startIdx: number,
  endIdx: number,
  side: 'new' | 'old',
): SelectedLineRange | null => {
  const lines = hunk.lines ?? [];
  if (lines.length === 0) return null;
  const lo = Math.max(0, Math.min(startIdx, endIdx));
  const hi = Math.min(lines.length - 1, Math.max(startIdx, endIdx));

  let startLine = 0;
  let endLine = 0;
  let anchorIdx = -1;
  const snippets: string[] = [];
  const highlightedIndices = new Set<number>();

  for (let i = lo; i <= hi; i += 1) {
    const ln = lines[i];
    if (ln.kind === 'meta') continue;
    if (side === 'old') {
      if (ln.kind === 'add' || ln.oldLine <= 0) continue;
      if (startLine === 0) startLine = ln.oldLine;
      endLine = ln.oldLine;
      anchorIdx = i;
      snippets.push(ln.content);
      highlightedIndices.add(i);
    } else {
      if (ln.kind === 'del' || ln.newLine <= 0) continue;
      if (startLine === 0) startLine = ln.newLine;
      endLine = ln.newLine;
      anchorIdx = i;
      snippets.push(ln.content);
      highlightedIndices.add(i);
    }
  }

  if (anchorIdx < 0 || startLine <= 0) return null;
  return {
    side,
    startLine,
    endLine,
    anchorIdx,
    lineContent: snippets.join('\n'),
    highlightedIndices,
  };
};

export const filterCommentsForChanges = (
  comments: readonly GitComment[],
  workDir: string,
  projectFolder: string,
): GitComment[] =>
  comments.filter(
    (c) => (c.prNumber ?? 0) === 0 && sameWorkDir(c.workDir, workDir, projectFolder),
  );

export const filterCommentsForPR = (
  comments: readonly GitComment[],
  prNumber: number,
): GitComment[] =>
  prNumber > 0 ? comments.filter((c) => c.prNumber === prNumber) : [];

export const countOpenCommentsByFile = (
  comments: readonly GitComment[],
): Record<string, number> => {
  const counts: Record<string, number> = {};
  for (const c of comments) {
    if (c.status !== 'open') continue;
    const key = normalizeCommentPath(c.filePath).toLowerCase();
    if (!key) continue;
    counts[key] = (counts[key] ?? 0) + 1;
  }
  return counts;
};

export const openCommentCountForPath = (
  counts: Readonly<Record<string, number>>,
  filePath: string,
): number => counts[normalizeCommentPath(filePath).toLowerCase()] ?? 0;

export const compactCommentSnippet = (body: string | undefined, maxLen = 84): string => {
  const single = (body ?? '').replace(/\s+/g, ' ').trim();
  if (single.length <= maxLen) return single;
  return `${single.slice(0, Math.max(1, maxLen - 1)).trimEnd()}…`;
};

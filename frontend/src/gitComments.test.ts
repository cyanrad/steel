import type { DiffHunk, FileDiff } from '../bindings/steel/internal/git/models.js';
import type { GitComment, GitCommentSide, GitCommentStatus } from '../bindings/steel/internal/store/models.js';
import {
  anchorCommentsToFileDiff,
  collectSelectedRange,
  compactCommentSnippet,
  countOpenCommentsByFile,
  diffLineSideAndNumber,
  filterCommentsForChanges,
  filterCommentsForPR,
  formatCommentAnchor,
  lineAnchorKey,
  openCommentCountForPath,
  sameWorkDir,
} from './gitComments.ts';

const eq = <T>(actual: T, expected: T, label: string): void => {
  const a = JSON.stringify(actual);
  const b = JSON.stringify(expected);
  if (a !== b) {
    throw new Error(`${label}: expected ${b}, got ${a}`);
  }
};

const mkComment = (overrides: Partial<GitComment>): GitComment => ({
  id: 'c-1',
  projectId: 'p-1',
  workDir: '',
  branch: 'main',
  prNumber: 0,
  filePath: 'src/app.ts',
  side: 'new' as GitCommentSide,
  startLine: 10,
  endLine: 10,
  lineContent: 'const x = 1;',
  body: 'Rename x to count.',
  status: 'open' as GitCommentStatus,
  resolutionNote: '',
  resolvedBy: '',
  resolvedAt: '',
  createdAt: '2026-12-21T00:00:00Z',
  updatedAt: '2026-12-21T00:00:00Z',
  ...overrides,
});

const sampleLines = [
  { kind: 'context', oldLine: 10, newLine: 10, content: 'const a = 1;' },
  { kind: 'del', oldLine: 11, newLine: 0, content: 'const oldVal = 2;' },
  { kind: 'add', oldLine: 0, newLine: 11, content: 'const nextVal = 3;' },
  { kind: 'add', oldLine: 0, newLine: 12, content: 'const extra = 4;' },
  { kind: 'context', oldLine: 12, newLine: 13, content: 'return a;' },
];

const sampleHunk: DiffHunk = {
  header: '@@ -10,4 +10,5 @@',
  oldStart: 10,
  oldLines: 4,
  newStart: 10,
  newLines: 5,
  lines: sampleLines,
};

const sampleDiff: FileDiff = {
  path: 'src/app.ts',
  oldPath: 'src/app.ts',
  status: 'M',
  binary: false,
  truncated: false,
  additions: 2,
  deletions: 1,
  hunks: [sampleHunk],
};

// formatCommentAnchor
eq(formatCommentAnchor(mkComment({ side: 'file' as GitCommentSide, startLine: 0, endLine: 0 })), 'FILE', 'file anchor');
eq(formatCommentAnchor(mkComment({ side: 'new' as GitCommentSide, startLine: 12, endLine: 12 })), 'L12', 'single new line');
eq(formatCommentAnchor(mkComment({ side: 'new' as GitCommentSide, startLine: 10, endLine: 12 })), 'L10-12', 'range new line');
eq(formatCommentAnchor(mkComment({ side: 'old' as GitCommentSide, startLine: 11, endLine: 11 })), 'OLD L11', 'old line');

// diffLineSideAndNumber
eq(diffLineSideAndNumber(sampleLines[0]), { side: 'new', lineNumber: 10 }, 'context maps to new side');
eq(diffLineSideAndNumber(sampleLines[1]), { side: 'old', lineNumber: 11 }, 'del maps to old side');
eq(diffLineSideAndNumber(sampleLines[2]), { side: 'new', lineNumber: 11 }, 'add maps to new side');
eq(diffLineSideAndNumber({ kind: 'meta', oldLine: 0, newLine: 0 }), null, 'meta line ignored');

// anchorCommentsToFileDiff
const anchored = anchorCommentsToFileDiff(sampleDiff, [
  mkComment({ id: 'c-file', side: 'file' as GitCommentSide, startLine: 0, endLine: 0 }),
  mkComment({ id: 'c-new', side: 'new' as GitCommentSide, startLine: 11, endLine: 12 }),
  mkComment({ id: 'c-old', side: 'old' as GitCommentSide, startLine: 11, endLine: 11 }),
  mkComment({ id: 'c-outdated', side: 'new' as GitCommentSide, startLine: 99, endLine: 99, status: 'resolved' as GitCommentStatus }),
  mkComment({ id: 'c-other', filePath: 'src/other.ts' }),
]);
eq(anchored.totalCount, 4, 'ignores comments for other files');
eq(anchored.openCount, 3, 'counts open comments for file');
eq(anchored.fileLevel.map((c) => c.id), ['c-file'], 'file-level comment anchored');
eq(anchored.byLineKey[lineAnchorKey(0, 3)]?.map((c) => c.id), ['c-new'], 'range anchors at endLine 12 (index 3)');
eq(anchored.byLineKey[lineAnchorKey(0, 1)]?.map((c) => c.id), ['c-old'], 'old side anchors at del line 11 (index 1)');
eq(anchored.outdated.map((c) => c.id), ['c-outdated'], 'unmatched line goes to outdated');

// collectSelectedRange across add & context lines skips del lines on new side
const range = collectSelectedRange(sampleHunk, 0, 3, 'new');
eq(range?.startLine, 10, 'range startLine');
eq(range?.endLine, 12, 'range endLine');
eq(range?.anchorIdx, 3, 'range anchorIdx');
eq(range?.lineContent, 'const a = 1;\nconst nextVal = 3;\nconst extra = 4;', 'range lineContent excludes deleted line');
eq(Array.from(range?.highlightedIndices ?? []), [0, 2, 3], 'highlighted indices on new side');

// sameWorkDir & filter helpers
eq(sameWorkDir('', 'C:\\Repo', 'C:\\Repo'), true, 'empty workDir matches project folder');
eq(sameWorkDir('C:/Repo/', '', 'C:\\Repo'), true, 'project folder matches empty active workDir');
eq(sameWorkDir('C:\\Worktrees\\feat', 'C:\\Repo', 'C:\\Repo'), false, 'worktree does not match root');

const mixed = [
  mkComment({ id: 'root-open', workDir: '', prNumber: 0, filePath: 'src/A.ts' }),
  mkComment({ id: 'wt-open', workDir: 'C:\\wt\\feat', prNumber: 0, filePath: 'src/A.ts' }),
  mkComment({ id: 'pr-open', workDir: '', prNumber: 12, filePath: 'src/A.ts' }),
  mkComment({ id: 'root-res', workDir: '', prNumber: 0, filePath: 'src/A.ts', status: 'resolved' as GitCommentStatus }),
];
eq(
  filterCommentsForChanges(mixed, '', 'C:\\Repo').map((c) => c.id),
  ['root-open', 'root-res'],
  'filterCommentsForChanges isolates workDir and excludes PR comments',
);
eq(
  filterCommentsForPR(mixed, 12).map((c) => c.id),
  ['pr-open'],
  'filterCommentsForPR selects exact PR comments',
);

// countOpenCommentsByFile
const counts = countOpenCommentsByFile(filterCommentsForChanges(mixed, '', 'C:\\Repo'));
eq(openCommentCountForPath(counts, 'src\\a.ts'), 1, 'case-insensitive slash-normalized lookup');

// compactCommentSnippet
eq(compactCommentSnippet('  Line one\n\n  Line two  ', 12), 'Line one Li…', 'compact snippet truncates cleanly');

console.log('gitComments tests passed');

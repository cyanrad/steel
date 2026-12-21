import type { BranchInfo } from '../bindings/steel/internal/git/models.js';
import {
  buildChangeTree,
  checksStateMeta,
  clampRailWidth,
  detectHighlightLang,
  diffStatBlocks,
  fileStatusMeta,
  filterBranches,
  formatBytes,
  isSamePath,
  parseStashSummary,
  prStateMeta,
  sanitizeBranchInput,
  selectRecentBranches,
  workflowRunMeta,
} from './gitMeta.ts';

const eq = <T>(actual: T, expected: T, label: string): void => {
  const a = JSON.stringify(actual);
  const b = JSON.stringify(expected);
  if (a !== b) {
    throw new Error(`${label}: expected ${b}, got ${a}`);
  }
};

// sanitizeBranchInput
eq(sanitizeBranchInput('  feat/My Feature!! '), 'feat/My-Feature', 'sanitize branch spaces & symbols');
eq(sanitizeBranchInput('--fix--bug--'), 'fix-bug', 'sanitize leading/trailing dashes');

// filterBranches splits local & remote and filters by name or subject
const sampleBranches: BranchInfo[] = [
  {
    name: 'main',
    shortName: 'main',
    isCurrent: true,
    isRemote: false,
    remote: '',
    upstream: 'origin/main',
    ahead: 1,
    behind: 0,
    commitSha: 'abc1234',
    commitSubject: 'Init project',
    commitDate: '1 hour ago',
    worktreePath: '/repo',
  },
  {
    name: 'feat/github-ui',
    shortName: 'feat/github-ui',
    isCurrent: false,
    isRemote: false,
    remote: '',
    upstream: '',
    ahead: 0,
    behind: 0,
    commitSha: 'def5678',
    commitSubject: 'Add PR viewer',
    commitDate: '5 minutes ago',
    worktreePath: '',
  },
  {
    name: 'origin/main',
    shortName: 'origin/main',
    isCurrent: false,
    isRemote: true,
    remote: 'origin',
    upstream: '',
    ahead: 0,
    behind: 0,
    commitSha: 'abc1234',
    commitSubject: 'Init project',
    commitDate: '1 hour ago',
    worktreePath: '',
  },
];

const all = filterBranches(sampleBranches, '');
eq(all.local.length, 2, 'all local count');
eq(all.remote.length, 1, 'all remote count');

const filtered = filterBranches(sampleBranches, 'pr viewer');
eq(filtered.local.map((b) => b.name), ['feat/github-ui'], 'filter by commit subject');
eq(filtered.remote.length, 0, 'remote filtered out');

// selectRecentBranches returns 3 most recent non-current branches when empty, and searches all when non-empty
const manyBranches: BranchInfo[] = [
  ...sampleBranches,
  {
    name: 'fix/alpha',
    shortName: 'fix/alpha',
    isCurrent: false,
    isRemote: false,
    remote: '',
    upstream: '',
    ahead: 0,
    behind: 0,
    commitSha: '1111111',
    commitSubject: 'Alpha fix',
    commitDate: '2 minutes ago',
    worktreePath: '',
  },
  {
    name: 'feat/beta',
    shortName: 'feat/beta',
    isCurrent: false,
    isRemote: false,
    remote: '',
    upstream: '',
    ahead: 0,
    behind: 0,
    commitSha: '2222222',
    commitSubject: 'Beta feature',
    commitDate: '3 minutes ago',
    worktreePath: '',
  },
  {
    name: 'chore/gamma',
    shortName: 'chore/gamma',
    isCurrent: false,
    isRemote: false,
    remote: '',
    upstream: '',
    ahead: 0,
    behind: 0,
    commitSha: '3333333',
    commitSubject: 'Gamma cleanup',
    commitDate: '4 minutes ago',
    worktreePath: '',
  },
  {
    name: 'origin/release-v2',
    shortName: 'origin/release-v2',
    isCurrent: false,
    isRemote: true,
    remote: 'origin',
    upstream: '',
    ahead: 0,
    behind: 0,
    commitSha: '4444444',
    commitSubject: 'Release v2',
    commitDate: '1 day ago',
    worktreePath: '',
  },
];

const recentThree = selectRecentBranches(manyBranches, 'main', '', 3);
eq(
  recentThree.local.map((b) => b.name),
  ['feat/github-ui', 'fix/alpha', 'feat/beta'],
  'top 3 recent local branches excluding current',
);
eq(recentThree.remote.length, 0, 'no remote needed when 3 local exist');

const recentFill = selectRecentBranches(
  [sampleBranches[0], sampleBranches[2], manyBranches[6]],
  'main',
  '',
  3,
);
eq(recentFill.local.length, 0, 'no other local branches');
eq(
  recentFill.remote.map((b) => b.name),
  ['origin/release-v2'],
  'remote fills remaining slots while skipping duplicate of current branch',
);

const recentSearch = selectRecentBranches(manyBranches, 'main', 'gamma', 3);
eq(recentSearch.local.map((b) => b.name), ['chore/gamma'], 'typing searches full branch list');

// status & PR & workflow metadata
eq(fileStatusMeta('A').short, 'A', 'added badge');
eq(fileStatusMeta('?').label, 'Untracked', 'untracked badge');
eq(prStateMeta({ state: 'OPEN', isDraft: true }).short, 'DRAFT', 'draft PR badge');
eq(prStateMeta({ state: 'MERGED', isDraft: false }).short, 'MERGED', 'merged PR badge');
eq(checksStateMeta('FAILURE').short, 'FAIL', 'failed checks badge');
eq(workflowRunMeta({ status: 'in_progress', conclusion: '' }).short, 'RUN', 'running workflow badge');
eq(workflowRunMeta({ status: 'completed', conclusion: 'success' }).short, 'PASS', 'passed workflow badge');

// path & formatting helpers
eq(isSamePath('C:\\Repo\\Worktree\\', 'c:/repo/worktree'), true, 'Windows case/slash path equality');
eq(detectHighlightLang('internal/git/viewer.go'), 'go', 'detect go language');
for (const [path, language] of Object.entries({
  'frontend/src/GitView.svelte': 'svelte', 'store.svelte.ts': 'svelte-script',
  'web\\App.VUE': 'vue', 'page.astro': 'astro', 'Button.tsx': 'typescript', 'App.jsx': 'javascript',
  'welcome.blade.php': 'blade', 'view.cshtml': 'razor', 'layout.njk': 'django', 'index.html.erb': 'erb',
  'test.exs': 'elixir', 'app.fsx': 'fsharp', 'app.dart': 'dart', 'view.mm': 'objectivec',
  'main.ml': 'ocaml', 'test.jl': 'julia', 'test.cljc': 'clojure', 'main.rs': 'rust',
  'app.csproj': 'xml', 'schema.prisma': 'prisma', 'config.tf': 'hcl', 'api.graphqls': 'graphql',
  'Containerfile.prod': 'dockerfile', 'Dockerfile': 'dockerfile', 'CMakeLists.txt': 'cmake',
  '.env.production.local': 'bash', '.github/workflows/test.yml': 'yaml', 'Cargo.lock': 'ini',
  'Gemfile': 'ruby', 'nginx.conf': 'nginx', 'script.psm1': 'powershell', 'file.toml': 'ini',
  'foo.constructor': '', 'unknown': '', 'file.unknownext': '',
})) eq(detectHighlightLang(path), language, `language for ${path}`);
eq(detectHighlightLang('bin/tool', '#!/usr/bin/env python3.12\nprint(123)'), 'python', 'versioned shebang');
eq(detectHighlightLang('bin/tool', '#!/usr/bin/node'), 'javascript', 'node shebang');
eq(detectHighlightLang('bin/tool.py', '#!/bin/bash'), 'python', 'known extension wins over shebang');
eq(formatBytes(2048), '2.0 KB', 'format KB');
eq(
  parseStashSummary('On master: WIP fact_listing_image', 'stash@{0}'),
  { branch: 'master', summary: 'WIP fact_listing_image', index: '@0' },
  'parse On <branch>: <msg> stash summary',
);
eq(
  parseStashSummary('WIP on feat/ui: 1a2b3c4 refactor header', 'stash@{2}'),
  { branch: 'feat/ui', summary: 'refactor header', index: '@2' },
  'parse WIP on <branch>: <sha> <msg> stash summary',
);
eq(diffStatBlocks(10, 0, 5), ['add', 'add', 'add', 'add', 'add'], 'all add stat blocks');
eq(diffStatBlocks(1, 99, 5), ['add', 'del', 'del', 'del', 'del'], 'mixed stat blocks preserve non-zero add');

// buildChangeTree compacts single-child folders, sorts folders before files, and preserves original paths
const tree = buildChangeTree([
  { path: 'README.md', status: 'M' },
  { path: 'frontend/src/Home.svelte', status: 'M' },
  { path: 'frontend/src/App.svelte', status: 'M' },
  { path: 'internal\\agent\\agent.go', status: 'M' },
  { path: 'internal/store/chats.go', status: 'A' },
  { path: 'go.mod', status: 'M' },
]);

eq(
  tree.map((n) => (n.kind === 'folder' ? `dir:${n.label}` : `file:${n.name}`)),
  ['dir:frontend/src', 'dir:internal', 'file:go.mod', 'file:README.md'],
  'top-level folders compacted and sorted before root files',
);

const feFolder = tree[0];
if (feFolder.kind !== 'folder') throw new Error('expected frontend/src folder');
eq(feFolder.key, 'frontend/src', 'compacted folder key');
eq(
  feFolder.children.map((c) => (c.kind === 'file' ? c.name : c.label)),
  ['App.svelte', 'Home.svelte'],
  'files inside compacted folder sorted alphabetically',
);
eq(
  feFolder.filePaths,
  ['frontend/src/App.svelte', 'frontend/src/Home.svelte'],
  'folder collects descendant file paths',
);

const internalFolder = tree[1];
if (internalFolder.kind !== 'folder') throw new Error('expected internal folder');
eq(
  internalFolder.children.map((c) => (c.kind === 'folder' ? `${c.label}:${c.key}` : c.name)),
  ['agent:internal/agent', 'store:internal/store'],
  'multi-child folder stays nested without over-compacting',
);
eq(
  internalFolder.filePaths,
  ['internal\\agent\\agent.go', 'internal/store/chats.go'],
  'folder preserves original paths including Windows backslashes',
);

// clampRailWidth respects min, max, and container width minus main-pane reserve
eq(clampRailWidth(120, 1200), 180, 'clamps to min width');
eq(clampRailWidth(800, 1200), 640, 'clamps to max width');
eq(clampRailWidth(500, 620), 360, 'respects container minMain reserve');
eq(clampRailWidth(320.6, 1200), 321, 'rounds to integer px');

// GDScript and Godot shader file detection
eq(detectHighlightLang('scripts/player.gd'), 'gdscript', 'detects .gd as gdscript');
eq(detectHighlightLang('shaders/water.gdshader'), 'glsl', 'detects .gdshader as glsl');

console.log('gitMeta tests passed');

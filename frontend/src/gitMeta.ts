import hljs from 'highlight.js';
import type { BranchInfo, PullRequestSummary, WorkflowRun } from '../bindings/steel/internal/git/models.js';

export interface BadgeMeta {
  label: string;
  short: string;
  color: string;
  bg: string;
}

export const fileStatusMeta = (status: string): BadgeMeta => {
  switch (status.toUpperCase()) {
    case 'A':
      return { label: 'Added', short: 'A', color: '#4ade80', bg: 'rgba(74, 222, 128, 0.14)' };
    case 'D':
      return { label: 'Deleted', short: 'D', color: '#f87171', bg: 'rgba(248, 113, 113, 0.14)' };
    case 'R':
      return { label: 'Renamed', short: 'R', color: '#c084fc', bg: 'rgba(192, 132, 252, 0.14)' };
    case 'C':
      return { label: 'Copied', short: 'C', color: '#38bdf8', bg: 'rgba(56, 189, 248, 0.14)' };
    case 'U':
      return { label: 'Conflict', short: 'U', color: '#fb923c', bg: 'rgba(251, 146, 60, 0.18)' };
    case '?':
      return { label: 'Untracked', short: '?', color: '#38bdf8', bg: 'rgba(56, 189, 248, 0.14)' };
    default:
      return { label: 'Modified', short: 'M', color: '#facc15', bg: 'rgba(250, 204, 21, 0.14)' };
  }
};

export const prStateMeta = (pr: Pick<PullRequestSummary, 'state' | 'isDraft'>): BadgeMeta => {
  const st = (pr.state || '').toUpperCase();
  if (st === 'MERGED') {
    return { label: 'Merged', short: 'MERGED', color: '#c084fc', bg: 'rgba(192, 132, 252, 0.16)' };
  }
  if (st === 'CLOSED') {
    return { label: 'Closed', short: 'CLOSED', color: '#f87171', bg: 'rgba(248, 113, 113, 0.16)' };
  }
  if (pr.isDraft) {
    return { label: 'Draft', short: 'DRAFT', color: '#a1a1aa', bg: 'rgba(161, 161, 170, 0.16)' };
  }
  return { label: 'Open', short: 'OPEN', color: '#4ade80', bg: 'rgba(74, 222, 128, 0.16)' };
};

export const checksStateMeta = (state: string): BadgeMeta => {
  switch ((state || '').toUpperCase()) {
    case 'SUCCESS':
      return { label: 'Checks passed', short: 'PASS', color: '#4ade80', bg: 'rgba(74, 222, 128, 0.14)' };
    case 'FAILURE':
      return { label: 'Checks failed', short: 'FAIL', color: '#f87171', bg: 'rgba(248, 113, 113, 0.14)' };
    case 'PENDING':
      return { label: 'Checks running', short: 'RUN', color: '#fbbf24', bg: 'rgba(251, 191, 36, 0.14)' };
    default:
      return { label: 'No checks', short: '—', color: '#71717a', bg: 'rgba(113, 113, 122, 0.12)' };
  }
};

export const workflowRunMeta = (
  run: Pick<WorkflowRun, 'status' | 'conclusion'>,
): BadgeMeta => {
  const st = (run.status || '').toLowerCase();
  const concl = (run.conclusion || '').toLowerCase();
  if (st === 'queued' || st === 'in_progress' || st === 'waiting' || st === 'requested') {
    return { label: 'Running', short: 'RUN', color: '#fbbf24', bg: 'rgba(251, 191, 36, 0.14)' };
  }
  if (concl === 'success') {
    return { label: 'Success', short: 'PASS', color: '#4ade80', bg: 'rgba(74, 222, 128, 0.14)' };
  }
  if (concl === 'failure' || concl === 'timed_out' || concl === 'action_required') {
    return { label: 'Failed', short: 'FAIL', color: '#f87171', bg: 'rgba(248, 113, 113, 0.14)' };
  }
  if (concl === 'cancelled' || concl === 'skipped') {
    return { label: concl, short: concl.slice(0, 4).toUpperCase(), color: '#a1a1aa', bg: 'rgba(161, 161, 170, 0.14)' };
  }
  return { label: st || 'Unknown', short: 'INFO', color: '#a1a1aa', bg: 'rgba(161, 161, 170, 0.14)' };
};

export const filterBranches = (
  branches: readonly BranchInfo[],
  query: string,
): { local: BranchInfo[]; remote: BranchInfo[] } => {
  const q = query.trim().toLowerCase();
  const local: BranchInfo[] = [];
  const remote: BranchInfo[] = [];
  for (const b of branches) {
    if (q && !b.name.toLowerCase().includes(q) && !b.commitSubject.toLowerCase().includes(q)) {
      continue;
    }
    if (b.isRemote) {
      remote.push(b);
    } else {
      local.push(b);
    }
  }
  return { local, remote };
};

export const selectRecentBranches = (
  branches: readonly BranchInfo[],
  currentBranch: string,
  query: string,
  recentLimit = 3,
): { local: BranchInfo[]; remote: BranchInfo[] } => {
  const q = query.trim().toLowerCase();
  if (q !== '') {
    return filterBranches(branches, q);
  }
  const cur = currentBranch.trim();
  const local: BranchInfo[] = [];
  const remote: BranchInfo[] = [];
  const seenNames = new Set<string>();
  if (cur) seenNames.add(cur.toLowerCase());

  for (const b of branches) {
    if (local.length >= recentLimit) break;
    if (b.isRemote) continue;
    if (cur && b.name === cur) continue;
    local.push(b);
    seenNames.add(b.name.toLowerCase());
  }

  const remaining = recentLimit - local.length;
  if (remaining > 0) {
    for (const b of branches) {
      if (remote.length >= remaining) break;
      if (!b.isRemote) continue;
      const bare =
        b.remote && b.name.startsWith(`${b.remote}/`)
          ? b.name.slice(b.remote.length + 1)
          : b.name;
      if (seenNames.has(bare.toLowerCase())) continue;
      remote.push(b);
      seenNames.add(bare.toLowerCase());
    }
  }

  return { local, remote };
};

export const sanitizeBranchInput = (raw: string): string =>
  raw
    .trim()
    .replace(/\s+/g, '-')
    .replace(/[^a-zA-Z0-9._/-]/g, '-')
    .replace(/-{2,}/g, '-')
    .replace(/^[-./]+|[-./]+$/g, '');

export const isSamePath = (a: string | undefined, b: string | undefined): boolean => {
  const na = (a ?? '').trim().replace(/[\\/]+$/, '').replace(/\\/g, '/').toLowerCase();
  const nb = (b ?? '').trim().replace(/[\\/]+$/, '').replace(/\\/g, '/').toLowerCase();
  return na !== '' && na === nb;
};

export const formatCompactTime = (iso: string | undefined): string => {
  if (!iso) return '';
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return iso;
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diffSec < 60) return 'just now';
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h ago`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay < 30) return `${diffDay}d ago`;
  const diffMo = Math.floor(diffDay / 30);
  if (diffMo < 12) return `${diffMo}mo ago`;
  return `${Math.floor(diffMo / 12)}y ago`;
};

export const formatBytes = (bytes: number): string => {
  if (!Number.isFinite(bytes) || bytes < 0) return '0 B';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
};

export interface ParsedStashSummary {
  summary: string;
  branch: string;
  index: string;
}

export const parseStashSummary = (message: string, ref = ''): ParsedStashSummary => {
  const raw = (message ?? '').trim();
  const idxMatch = /\{(\d+)\}/.exec(ref);
  const index = idxMatch ? `@${idxMatch[1]}` : ref;

  const wipMatch = /^WIP on ([^:]+):\s*(?:[0-9a-f]{6,12}\s+)?(.*)$/i.exec(raw);
  if (wipMatch) {
    return {
      branch: wipMatch[1].trim(),
      summary: wipMatch[2].trim() || raw,
      index,
    };
  }
  const onMatch = /^On ([^:]+):\s*(.*)$/i.exec(raw);
  if (onMatch) {
    return {
      branch: onMatch[1].trim(),
      summary: onMatch[2].trim() || raw,
      index,
    };
  }
  return {
    branch: '',
    summary: raw || ref || 'Stashed changes',
    index,
  };
};

// Index the bundled grammars once. Never run highlightAuto over a repository.
const extensions = new Map<string, string>();
for (const lang of hljs.listLanguages()) {
  extensions.set(lang, lang);
  for (const alias of hljs.getLanguage(lang)?.aliases ?? []) extensions.set(alias, lang);
}

// File extensions which are not grammar aliases, or need disambiguation.
const extraExtensions: Record<string, string> = {
  svelte: 'svelte', vue: 'vue', astro: 'astro', ejs: 'ejs', razor: 'razor cshtml',
  handlebars: 'mustache', blade: 'blade.php',
  django: 'jinja jinja2 j2 njk nunjucks djhtml', twig: 'liquid',
  'php-template': 'phtml', php: 'php3 php4 php5 phps phpt',
  xml: 'htm xaml axaml axml xslt dtd wsdl csproj fsproj vbproj props targets resx nuspec config storyboard xib pom manifest',
  javascript: 'es es6 jsm', scss: 'sass pcss postcss wxss',
  markdown: 'mdx mdown mkdn qmd rmd svx', json: 'jsonl ndjson geojson ipynb webmanifest har map gltf code-workspace',
  yaml: 'yml.in eyaml', ini: 'cfg conf editorconfig gitconfig gitmodules npmrc pylintrc',
  bash: 'env bashrc zshrc bash_profile zprofile profile ksh fish command',
  powershell: 'psm1 psd1', makefile: 'mkinc', dockerfile: 'containerfile',
  python: 'pyi pyw pyx pxd pxi bzl star', ruby: 'rake ru rbw builder jbuilder podspec',
  perl: 't plx', lua: 'luau', r: 'rprofile', julia: 'jl',
  clojure: 'cljs cljc bb', haskell: 'lhs', erlang: 'hrl', ocaml: 'ml mli', fsharp: 'fsx fsi',
  csharp: 'csx cake', cpp: 'ipp tpp inl ixx cppm cu cuh', objectivec: 'm mm',
  groovy: 'gvy gy gsh', scala: 'sc sbt',
  glsl: 'vert frag geom comp tesc tese glslinc gdshader gdshaderinc', x86asm: 'asm s inc', vhdl: 'vhd',
  gdscript: 'gd gdscript',
  verilog: 'vh', fortran: 'f for f77 f03 f08', lisp: 'el lsp cl', scheme: 'ss rkt',
  sql: 'ddl dml mysql sqlite hive hql cql', pgsql: 'psql plpgsql', graphql: 'graphqls gqls',
  protobuf: 'protodevel', http: 'rest', latex: 'sty cls', wasm: 'wat wast',
  autoit: 'au3', vim: 'vimrc', nsis: 'nsi nsh',
  freedesktop: 'service socket timer target mount path', apache: 'htaccess',
  hcl: 'tf tfvars hcl', prisma: 'prisma',
};
for (const [lang, suffixes] of Object.entries(extraExtensions)) {
  for (const suffix of suffixes.split(' ')) extensions.set(suffix, lang);
}

const filenames = new Map(Object.entries({
  makefile: 'makefile', gnumakefile: 'makefile', justfile: 'makefile',
  'cmakelists.txt': 'cmake', 'nginx.conf': 'nginx', 'httpd.conf': 'apache',
  gemfile: 'ruby', rakefile: 'ruby', podfile: 'ruby', fastfile: 'ruby', vagrantfile: 'ruby',
  jenkinsfile: 'groovy', build: 'python', workspace: 'python', 'wscript': 'python',
  'cargo.lock': 'ini', pipfile: 'ini', 'poetry.lock': 'ini', 'uv.lock': 'ini',
  'yarn.lock': 'yaml', '.clang-format': 'yaml', '.clang-tidy': 'yaml',
  '.babelrc': 'json', '.prettierrc': 'json', '.eslintrc': 'json', '.swcrc': 'json',
  '.gitignore': 'properties', '.dockerignore': 'properties', '.gitattributes': 'properties',
  '.npmignore': 'properties', '.envrc': 'bash', '.zshenv': 'bash', '.bash_aliases': 'bash',
}));

export const detectHighlightLang = (filePath: string, content = ''): string => {
  const base = (filePath.split(/[\\/]/).pop() ?? '').toLowerCase();
  if (/^(?:dockerfile|containerfile)(?:\.|$)/.test(base)) return 'dockerfile';
  if (/^\.env(?:\.|$)/.test(base)) return 'bash';
  if (/\.svelte\.[cm]?[jt]s$/.test(base)) return 'svelte-script';
  const exact = filenames.get(base);
  if (exact) return exact;
  const dot = base.lastIndexOf('.');
  if (dot >= 0) {
    const ext = base.slice(dot + 1);
    const compound = base.slice(base.lastIndexOf('.', dot - 1) + 1);
    const lang = extensions.get(compound) ?? extensions.get(ext);
    if (lang) return lang;
  }
  if (content.startsWith('#!')) {
    const interpreter = content.slice(0, 256).split('\n', 1)[0]
      .match(/\b(bash|sh|zsh|fish|ksh|dash|python|node|deno|bun|ruby|perl|lua|pwsh|php|awk)(?:\d+(?:\.\d+)*)?\b/)?.[1];
    if (interpreter === 'node' || interpreter === 'bun') return 'javascript';
    if (interpreter === 'deno') return 'typescript';
    if (interpreter === 'dash') return 'bash';
    if (interpreter) return extensions.get(interpreter) ?? '';
  }
  return '';
};

export const diffStatBlocks = (
  additions: number,
  deletions: number,
  slots = 5,
): ('add' | 'del' | 'neutral')[] => {
  const total = additions + deletions;
  if (total <= 0) return Array.from({ length: slots }, () => 'neutral');
  let addCount = Math.round((additions / total) * slots);
  let delCount = Math.round((deletions / total) * slots);
  if (additions > 0 && addCount === 0) addCount = 1;
  if (deletions > 0 && delCount === 0) delCount = 1;
  while (addCount + delCount > slots) {
    if (addCount >= delCount && addCount > 0) addCount--;
    else if (delCount > 0) delCount--;
  }
  const blocks: ('add' | 'del' | 'neutral')[] = [];
  for (let i = 0; i < addCount; i++) blocks.push('add');
  for (let i = 0; i < delCount; i++) blocks.push('del');
  while (blocks.length < slots) blocks.push('neutral');
  return blocks;
};

export interface ChangeTreeFolder<T extends { path: string }> {
  kind: 'folder';
  key: string;
  label: string;
  children: ChangeTreeNode<T>[];
  filePaths: string[];
}

export interface ChangeTreeFile<T extends { path: string }> {
  kind: 'file';
  key: string;
  name: string;
  file: T;
}

export type ChangeTreeNode<T extends { path: string }> =
  | ChangeTreeFolder<T>
  | ChangeTreeFile<T>;

const compareNames = (a: string, b: string): number =>
  a.localeCompare(b, undefined, { sensitivity: 'base' }) || (a < b ? -1 : a > b ? 1 : 0);

export const buildChangeTree = <T extends { path: string }>(
  files: readonly T[],
): ChangeTreeNode<T>[] => {
  interface DraftDir {
    name: string;
    key: string;
    dirs: Map<string, DraftDir>;
    files: ChangeTreeFile<T>[];
  }

  const root: DraftDir = { name: '', key: '', dirs: new Map(), files: [] };

  for (const file of files) {
    const parts = file.path.replace(/\\/g, '/').split('/').filter(Boolean);
    if (parts.length <= 1) {
      root.files.push({
        kind: 'file',
        key: file.path,
        name: parts[0] ?? file.path,
        file,
      });
      continue;
    }

    let cur = root;
    for (let i = 0; i < parts.length - 1; i++) {
      const seg = parts[i];
      let next = cur.dirs.get(seg);
      if (!next) {
        next = {
          name: seg,
          key: cur.key ? `${cur.key}/${seg}` : seg,
          dirs: new Map(),
          files: [],
        };
        cur.dirs.set(seg, next);
      }
      cur = next;
    }

    cur.files.push({
      kind: 'file',
      key: file.path,
      name: parts[parts.length - 1],
      file,
    });
  }

  const finalize = (dir: DraftDir): ChangeTreeNode<T>[] => {
    const folders: ChangeTreeFolder<T>[] = [];
    for (const childDir of dir.dirs.values()) {
      let children = finalize(childDir);
      let label = childDir.name;
      let key = childDir.key;
      // Compact single-child directory chains (e.g. frontend -> src => frontend/src).
      while (children.length === 1 && children[0].kind === 'folder') {
        const only = children[0];
        label = `${label}/${only.label}`;
        key = only.key;
        children = only.children;
      }
      const filePaths: string[] = [];
      for (const node of children) {
        if (node.kind === 'file') filePaths.push(node.file.path);
        else filePaths.push(...node.filePaths);
      }
      folders.push({
        kind: 'folder',
        key,
        label,
        children,
        filePaths,
      });
    }

    folders.sort((a, b) => compareNames(a.label, b.label));
    const sortedFiles = [...dir.files].sort((a, b) => compareNames(a.name, b.name));
    return [...folders, ...sortedFiles];
  };

  return finalize(root);
};

export const clampRailWidth = (
  width: number,
  containerWidth?: number,
  min = 180,
  max = 640,
  minMain = 260,
): number => {
  const effectiveMax =
    containerWidth !== undefined && Number.isFinite(containerWidth) && containerWidth > 0
      ? Math.max(min, Math.min(max, containerWidth - minMain))
      : max;
  const rounded = Number.isFinite(width) ? Math.round(width) : min;
  return Math.max(min, Math.min(effectiveMax, rounded));
};


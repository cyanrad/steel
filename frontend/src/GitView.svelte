<script lang="ts">
  import IconButton from './IconButton.svelte';
  import { onMount, untrack } from 'svelte';
  import { Events } from '@wailsio/runtime';
  import {
    AddRemote,
    CheckoutPullRequest,
    ClosePullRequest,
    CommentGitHubIssue,
    CommentPullRequest,
    Commit,
    CreateGitHubIssue,
    CreateGitHubRepo,
    CreatePullRequest,
    DiscardFile,
    Fetch,
    GetFileDiff,
    GetGitHubIssueDetail,
    GetGitHubStatus,
    GetPullRequestDetail,
    GetRepoInfo,
    GetStatus,
    InitRepo,
    ListBranches,
    ListGitHubIssues,
    ListPullRequests,
    ListReleases,
    ListStashes,
    ListWorkflowRuns,
    MergePullRequest,
    OpenExternalURL,
    Pull,
    Push,
    ReopenPullRequest,
    RerunWorkflowRun,
    SetGitHubIssueState,
    StageFiles,
    StashDrop,
    StashPop,
    StashSave,
    UnstageFiles,
  } from '../bindings/steel/internal/git/service.js';
  import type {
    BranchInfo,
    FileChange,
    FileDiff,
    GitHubIssueDetail,
    GitHubIssueSummary,
    GitHubRelease,
    GitHubStatus,
    PullRequestDetail,
    PullRequestSummary,
    RepoInfo,
    StashEntry,
    WorkflowRun,
    WorkingTreeStatus,
  } from '../bindings/steel/internal/git/models.js';
  import {
    ClearResolvedGitComments,
    CreateGitComment,
    CreateTicket,
    DeleteGitComment,
    ListGitComments,
    ReopenGitComment,
    ResolveGitComment,
    UpdateGitComment,
  } from '../bindings/steel/internal/store/store.js';
  import {
    GitCommentSide,
    TicketImportance,
    TicketStatus,
    TicketUrgency,
    type GitComment,
    type Project,
  } from '../bindings/steel/internal/store/models.js';
  import type { AgentStreamEvent } from './agentMeta.js';
  import {
    compactCommentSnippet,
    countOpenCommentsByFile,
    filterCommentsForChanges,
    filterCommentsForPR,
    formatCommentAnchor,
    openCommentCountForPath,
    sameCommentPath,
    type GitCommentDraft,
  } from './gitComments.js';
  import ProjectSelector from './ProjectSelector.svelte';
  import GitBranchSelector from './GitBranchSelector.svelte';
  import GitDiffViewer from './GitDiffViewer.svelte';
  import { renderMarkdown } from './markdown.js';
  import {
    buildChangeTree,
    checksStateMeta,
    clampRailWidth,
    fileStatusMeta,
    formatCompactTime,
    isSamePath,
    parseStashSummary,
    prStateMeta,
    sanitizeBranchInput,
    workflowRunMeta,
    type ChangeTreeNode,
  } from './gitMeta.js';

  type GitTab = 'changes' | 'prs' | 'issues' | 'actions';

  let {
    projects,
    selectedProjectId,
    initialWorkDir = '',
    onSelectProject,
    onStartChatInWorktree: _onStartChatInWorktree,
    onTicketsChanged,
  }: {
    projects: Project[];
    selectedProjectId: string | null;
    initialWorkDir?: string;
    onSelectProject: (project: Project) => void;
    onStartChatInWorktree?: (project: Project, workDir: string) => void;
    onTicketsChanged?: () => void;
  } = $props();

  const activeProject = $derived(
    projects.find((p) => p.id === selectedProjectId) ?? projects[0] ?? null,
  );

  let workDir = $state('');
  let tab = $state<GitTab>('changes');
  let gitRevision = $state(0);

  // Core repo & GitHub state
  let repoInfo = $state<RepoInfo | null>(null);
  let ghStatus = $state<GitHubStatus | null>(null);
  let loadingRepo = $state(false);
  let opBusy = $state('');
  let banner = $state<{ tone: 'ok' | 'err'; text: string } | null>(null);
  let bannerTimer: ReturnType<typeof setTimeout> | null = null;

  interface ConfirmDialogState {
    title: string;
    message: string;
    detailPath?: string;
    confirmLabel: string;
    busyLabel: string;
    tone: 'danger' | 'primary';
    onConfirm: () => Promise<void>;
  }

  let confirmDialog = $state<ConfirmDialogState | null>(null);
  let confirmBusy = $state(false);
  let confirmCancelBtn = $state<HTMLButtonElement | null>(null);
  let confirmBackdropDown = false;

  $effect(() => {
    if (confirmDialog && confirmCancelBtn) {
      confirmCancelBtn.focus();
    }
  });

  const closeConfirmDialog = (): void => {
    if (confirmBusy) return;
    confirmDialog = null;
  };

  const runConfirmDialog = async (): Promise<void> => {
    const dlg = confirmDialog;
    if (!dlg || confirmBusy) return;
    confirmBusy = true;
    try {
      await dlg.onConfirm();
      confirmDialog = null;
    } finally {
      confirmBusy = false;
    }
  };

  const splitDisplayPath = (fullPath: string): { dir: string; name: string } => {
    const norm = fullPath.replace(/\\/g, '/');
    const idx = norm.lastIndexOf('/');
    if (idx < 0) return { dir: '', name: fullPath };
    return { dir: fullPath.slice(0, idx + 1), name: fullPath.slice(idx + 1) };
  };

  // Remote setup forms
  let linkRemoteOpen = $state(false);
  let remoteUrlInput = $state('');
  let publishGhOpen = $state(false);
  let publishRepoName = $state('');
  let publishRepoDesc = $state('');
  let publishPrivate = $state(true);

  // Changes tab state
  let wtStatus = $state<WorkingTreeStatus | null>(null);
  let stashes = $state<StashEntry[]>([]);
  let selectedFile = $state<{ path: string; staged: boolean } | null>(null);
  let activeFileDiff = $state<FileDiff | null>(null);
  let loadingDiff = $state(false);
  let commitMessage = $state('');
  let commitInputEl = $state<HTMLTextAreaElement | null>(null);
  let stashMessage = $state('');
  let stashesOpen = $state(false);
  let collapsedFolders = $state<Record<string, boolean>>({});

  // Local agent-only PR-style git comments state
  let gitComments = $state<GitComment[]>([]);
  let commentsCollapsedOverride = $state<boolean | null>(null);
  let showResolvedComments = $state(false);
  let focusedCommentId = $state<string | null>(null);

  // Resizable split sidebar state
  const DEFAULT_CHANGES_RAIL_WIDTH = 272;
  const DEFAULT_WIDE_RAIL_WIDTH = 332;
  const CHANGES_RAIL_KEY = 'cardivore.git.changesRailWidth';
  const WIDE_RAIL_KEY = 'cardivore.git.wideRailWidth';

  const loadSavedRailWidth = (storageKey: string, fallback: number, min: number): number => {
    try {
      const raw = localStorage.getItem(storageKey);
      if (raw) {
        const parsed = Number(raw);
        if (Number.isFinite(parsed) && parsed > 0) {
          return clampRailWidth(parsed, undefined, min, 640);
        }
      }
    } catch {}
    return fallback;
  };

  let changesRailWidth = $state(loadSavedRailWidth(CHANGES_RAIL_KEY, DEFAULT_CHANGES_RAIL_WIDTH, 180));
  let wideRailWidth = $state(loadSavedRailWidth(WIDE_RAIL_KEY, DEFAULT_WIDE_RAIL_WIDTH, 220));
  let activeResize = $state<{
    kind: 'changes' | 'wide';
    startX: number;
    startWidth: number;
    containerWidth: number;
  } | null>(null);

  // Local branches (for Actions branch filter)
  let branches = $state<BranchInfo[]>([]);

  // Pull Requests tab state
  let prStateFilter = $state<'open' | 'closed' | 'merged' | 'all'>('open');
  let prs = $state<PullRequestSummary[]>([]);
  let loadingPRs = $state(false);
  let selectedPRNumber = $state<number | null>(null);
  let prDetail = $state<PullRequestDetail | null>(null);
  let loadingPRDetail = $state(false);
  let prDetailSubTab = $state<'conversation' | 'files'>('conversation');
  let prCommentDraft = $state('');
  let prMergeMethod = $state<'merge' | 'squash' | 'rebase'>('squash');
  let prDeleteBranch = $state(false);
  let newPROpen = $state(false);
  let newPRTitle = $state('');
  let newPRBody = $state('');
  let newPRBase = $state('');
  let newPRHead = $state('');
  let newPRDraft = $state(false);
  let newPRAutoPush = $state(true);

  // Issues tab state
  let issueStateFilter = $state<'open' | 'closed' | 'all'>('open');
  let issues = $state<GitHubIssueSummary[]>([]);
  let loadingIssues = $state(false);
  let selectedIssueNumber = $state<number | null>(null);
  let issueDetail = $state<GitHubIssueDetail | null>(null);
  let loadingIssueDetail = $state(false);
  let issueCommentDraft = $state('');
  let newIssueOpen = $state(false);
  let newIssueTitle = $state('');
  let newIssueBody = $state('');
  let newIssueLabels = $state('');

  // Actions & Releases tab state
  let workflowRuns = $state<WorkflowRun[]>([]);
  let releases = $state<GitHubRelease[]>([]);
  let loadingActions = $state(false);
  let actionsBranchFilter = $state('');

  const stagedFiles = $derived((wtStatus?.files ?? []).filter((f) => f.staged));
  const unstagedFiles = $derived((wtStatus?.files ?? []).filter((f) => f.unstaged || f.untracked));
  const stagedTree = $derived(buildChangeTree(stagedFiles));
  const unstagedTree = $derived(buildChangeTree(unstagedFiles));
  const localBranches = $derived(branches.filter((b) => !b.isRemote));

  const changesComments = $derived(
    filterCommentsForChanges(gitComments, workDir, activeProject?.folder ?? ''),
  );
  const openChangesComments = $derived(changesComments.filter((c) => c.status === 'open'));
  const resolvedChangesComments = $derived(changesComments.filter((c) => c.status === 'resolved'));
  const visibleSidebarComments = $derived(
    showResolvedComments ? changesComments : openChangesComments,
  );
  const commentsExpanded = $derived(
    commentsCollapsedOverride !== null
      ? !commentsCollapsedOverride
      : openChangesComments.length > 0,
  );
  const openCommentsByFile = $derived(countOpenCommentsByFile(changesComments));
  const activePRComments = $derived(
    selectedPRNumber ? filterCommentsForPR(gitComments, selectedPRNumber) : [],
  );
  const openActivePRCommentsCount = $derived(
    activePRComments.filter((c) => c.status === 'open').length,
  );

  const folderToggleKey = (staged: boolean, key: string): string =>
    `${staged ? 's' : 'u'}:${key}`;

  const isFolderCollapsed = (staged: boolean, key: string): boolean =>
    Boolean(collapsedFolders[folderToggleKey(staged, key)]);

  const toggleFolder = (staged: boolean, key: string): void => {
    const k = folderToggleKey(staged, key);
    collapsedFolders[k] = !collapsedFolders[k];
  };

  const saveRailWidth = (kind: 'changes' | 'wide', width: number): void => {
    try {
      localStorage.setItem(kind === 'changes' ? CHANGES_RAIL_KEY : WIDE_RAIL_KEY, String(width));
    } catch {}
  };

  const startRailResize = (kind: 'changes' | 'wide', e: PointerEvent): void => {
    if (e.button !== 0) return;
    const handle = e.currentTarget as HTMLElement;
    const containerWidth = handle.parentElement?.getBoundingClientRect().width ?? 0;
    handle.setPointerCapture(e.pointerId);
    activeResize = {
      kind,
      startX: e.clientX,
      startWidth: kind === 'changes' ? changesRailWidth : wideRailWidth,
      containerWidth,
    };
    e.preventDefault();
  };

  const moveRailResize = (e: PointerEvent): void => {
    if (!activeResize) return;
    const min = activeResize.kind === 'changes' ? 180 : 220;
    const next = clampRailWidth(
      activeResize.startWidth + (e.clientX - activeResize.startX),
      activeResize.containerWidth,
      min,
      640,
      260,
    );
    if (activeResize.kind === 'changes') {
      changesRailWidth = next;
    } else {
      wideRailWidth = next;
    }
  };

  const endRailResize = (e: PointerEvent): void => {
    if (!activeResize) return;
    const { kind } = activeResize;
    const handle = e.currentTarget as HTMLElement;
    if (handle.hasPointerCapture(e.pointerId)) {
      handle.releasePointerCapture(e.pointerId);
    }
    activeResize = null;
    saveRailWidth(kind, kind === 'changes' ? changesRailWidth : wideRailWidth);
  };

  const resetRailWidth = (kind: 'changes' | 'wide'): void => {
    if (kind === 'changes') {
      changesRailWidth = DEFAULT_CHANGES_RAIL_WIDTH;
      saveRailWidth('changes', changesRailWidth);
    } else {
      wideRailWidth = DEFAULT_WIDE_RAIL_WIDTH;
      saveRailWidth('wide', wideRailWidth);
    }
  };

  const nudgeRailWidth = (kind: 'changes' | 'wide', delta: number, el: HTMLElement): void => {
    const min = kind === 'changes' ? 180 : 220;
    const cur = kind === 'changes' ? changesRailWidth : wideRailWidth;
    const containerWidth = el.parentElement?.getBoundingClientRect().width ?? 0;
    const next = clampRailWidth(cur + delta, containerWidth, min, 640, 260);
    if (kind === 'changes') changesRailWidth = next;
    else wideRailWidth = next;
    saveRailWidth(kind, next);
  };

  const notify = (tone: 'ok' | 'err', text: string): void => {
    banner = { tone, text };
    if (bannerTimer) clearTimeout(bannerTimer);
    bannerTimer = setTimeout(() => {
      banner = null;
    }, tone === 'err' ? 7000 : 4000);
  };

  onMount(() => {
    const offStream = Events.On('agent:stream', (event) => {
      const payload = event.data as AgentStreamEvent | AgentStreamEvent[];
      const ev = Array.isArray(payload) ? payload[0] : payload;
      if (!ev || ev.kind !== 'git_comments_changed') return;
      if (!ev.projectId || ev.projectId === activeProject?.id) {
        void loadGitComments();
      }
    });
    return () => {
      offStream();
    };
  });

  // Sync incoming worktree selection when navigating here from Home or a chat thread.
  let lastProjectId = '';
  $effect(() => {
    const pid = activeProject?.id ?? '';
    const initWd = initialWorkDir;
    untrack(() => {
      if (pid !== lastProjectId) {
        lastProjectId = pid;
        workDir = initWd;
        resetViewCaches();
        void refreshAll();
      } else if (initWd && !isSamePath(initWd, workDir)) {
        workDir = initWd;
        void refreshAll();
      }
    });
  });

  let refreshSeq = 0;
  let ghStatusPromise: Promise<GitHubStatus | null> | null = null;

  const resetViewCaches = (): void => {
    selectedFile = null;
    activeFileDiff = null;
    collapsedFolders = {};
    gitComments = [];
    commentsCollapsedOverride = null;
    focusedCommentId = null;
    selectedPRNumber = null;
    prDetail = null;
    selectedIssueNumber = null;
    issueDetail = null;
    prs = [];
    issues = [];
    workflowRuns = [];
    releases = [];
    branches = [];
    ghStatus = null;
    ghStatusPromise = null;
    linkRemoteOpen = false;
    publishGhOpen = false;
    newPROpen = false;
    newIssueOpen = false;
  };

  const ensureGitHubStatus = async (force = false): Promise<GitHubStatus | null> => {
    const proj = activeProject;
    if (!proj) return null;
    if (!force && ghStatus) return ghStatus;
    if (!force && ghStatusPromise) return ghStatusPromise;
    const wd = workDir;
    const seq = refreshSeq;
    const req = GetGitHubStatus(proj.id, wd)
      .then((gh) => {
        if (seq === refreshSeq) {
          ghStatus = gh ?? null;
        }
        return gh ?? null;
      })
      .catch(() => null)
      .finally(() => {
        if (ghStatusPromise === req) ghStatusPromise = null;
      });
    ghStatusPromise = req;
    return req;
  };

  const loadGitComments = async (): Promise<void> => {
    const proj = activeProject;
    if (!proj) {
      gitComments = [];
      return;
    }
    const targetProjectId = proj.id;
    try {
      const list = (await ListGitComments(targetProjectId, 'all')) ?? [];
      if (activeProject?.id === targetProjectId) {
        gitComments = list;
      }
    } catch {}
  };

  const toStoreCommentSide = (side: GitCommentDraft['side']): GitCommentSide => {
    if (side === 'old') return GitCommentSide.GitCommentSideOld;
    if (side === 'file') return GitCommentSide.GitCommentSideFile;
    return GitCommentSide.GitCommentSideNew;
  };

  const handleCreateGitComment = async (
    draft: GitCommentDraft,
    prNumber = 0,
    branchOverride = '',
  ): Promise<void> => {
    const proj = activeProject;
    if (!proj) return;
    try {
      const created = await CreateGitComment({
        projectId: proj.id,
        workDir: prNumber > 0 ? '' : workDir,
        branch: branchOverride || repoInfo?.branch || '',
        prNumber,
        filePath: draft.filePath,
        side: toStoreCommentSide(draft.side),
        startLine: draft.startLine,
        endLine: draft.endLine,
        lineContent: draft.lineContent,
        body: draft.body,
      });
      gitComments = [...gitComments, created];
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
      throw err;
    }
  };

  const handleUpdateGitComment = async (id: string, body: string): Promise<void> => {
    try {
      const updated = await UpdateGitComment(id, body);
      gitComments = gitComments.map((c) => (c.id === id ? updated : c));
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
      throw err;
    }
  };

  const handleResolveGitComment = async (id: string): Promise<void> => {
    try {
      const updated = await ResolveGitComment(id, '', 'user');
      gitComments = gitComments.map((c) => (c.id === id ? updated : c));
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    }
  };

  const handleReopenGitComment = async (id: string): Promise<void> => {
    try {
      const updated = await ReopenGitComment(id);
      gitComments = gitComments.map((c) => (c.id === id ? updated : c));
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    }
  };

  const handleDeleteGitComment = async (id: string): Promise<void> => {
    try {
      await DeleteGitComment(id);
      gitComments = gitComments.filter((c) => c.id !== id);
      if (focusedCommentId === id) focusedCommentId = null;
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    }
  };

  const handleClearResolvedGitComments = async (): Promise<void> => {
    const proj = activeProject;
    if (!proj) return;
    try {
      await ClearResolvedGitComments(proj.id);
      gitComments = gitComments.filter((c) => c.status !== 'resolved');
      notify('ok', 'Cleared resolved comments');
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    }
  };

  const jumpToComment = async (c: GitComment): Promise<void> => {
    const unstagedMatch = unstagedFiles.find((f) => sameCommentPath(f.path, c.filePath));
    const stagedMatch = stagedFiles.find((f) => sameCommentPath(f.path, c.filePath));
    const match = unstagedMatch
      ? { path: unstagedMatch.path, staged: false }
      : stagedMatch
        ? { path: stagedMatch.path, staged: true }
        : null;

    if (!match) {
      notify('ok', `${c.filePath} has no uncommitted diff - comment is still visible to agents.`);
      return;
    }

    if (selectedFile?.path !== match.path || Boolean(selectedFile?.staged) !== match.staged) {
      await selectChangedFile(match.path, match.staged);
    }
    // Clear then set so clicking the same comment repeatedly re-scrolls to it.
    focusedCommentId = null;
    queueMicrotask(() => {
      focusedCommentId = c.id;
    });
  };

  const refreshChangesOnly = async (): Promise<void> => {
    const proj = activeProject;
    if (!proj) return;
    const wd = workDir;
    const seq = refreshSeq;
    const [info] = await Promise.all([
      GetRepoInfo(proj.id, wd).catch(() => null),
      loadChanges(),
      loadGitComments(),
    ]);
    if (seq !== refreshSeq) return;
    if (info) {
      repoInfo = info;
      gitRevision += 1;
    }
  };

  const ensureBranchesLoaded = async (): Promise<void> => {
    const proj = activeProject;
    if (!proj || branches.length > 0) return;
    const wd = workDir;
    const seq = refreshSeq;
    try {
      const brs = (await ListBranches(proj.id, wd)) ?? [];
      if (seq !== refreshSeq) return;
      branches = brs;
    } catch {}
  };

  const refreshAll = async (): Promise<void> => {
    const proj = activeProject;
    if (!proj) {
      repoInfo = null;
      ghStatus = null;
      return;
    }
    const seq = ++refreshSeq;
    const wd = workDir;
    loadingRepo = true;
    try {
      // On the default Changes tab, kick off local status/diff in parallel with GetRepoInfo at t=0.
      // Never invoke GitHub CLI (`gh`) on local git tabs — only when opening PRs/Issues/Actions.
      const changesTask = tab === 'changes' ? loadChanges() : null;
      const commentsTask = loadGitComments();
      const info = await GetRepoInfo(proj.id, wd);
      await commentsTask;
      if (seq !== refreshSeq) return;
      repoInfo = info ?? null;
      gitRevision += 1;

      if (info?.isGitRepo) {
        if (changesTask) {
          await changesTask;
        } else {
          await refreshActiveTab();
        }
      } else {
        ghStatus = null;
        ghStatusPromise = null;
        branches = [];
        wtStatus = null;
      }
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      if (seq === refreshSeq) {
        loadingRepo = false;
      }
    }
  };

  const refreshActiveTab = async (): Promise<void> => {
    if (!activeProject || !repoInfo?.isGitRepo) return;
    switch (tab) {
      case 'changes':
        await loadChanges();
        break;
      case 'prs':
        await loadPRs();
        break;
      case 'issues':
        await loadIssues();
        break;
      case 'actions':
        void ensureBranchesLoaded();
        await loadActionsAndReleases();
        break;
    }
  };

  const switchTab = (next: GitTab): void => {
    tab = next;
    void refreshActiveTab();
  };

  // --- Top-level git & remote actions ---
  const handleInitRepo = async (): Promise<void> => {
    if (!activeProject || opBusy) return;
    opBusy = 'Initializing repository...';
    try {
      await InitRepo(activeProject.id);
      notify('ok', 'Initialized local git repository');
      await refreshAll();
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  const handleFetch = async (): Promise<void> => {
    if (!activeProject || opBusy) return;
    opBusy = 'Fetching...';
    try {
      const res = await Fetch(activeProject.id, workDir, '');
      notify('ok', res.summary || 'Fetched remotes');
      await refreshAll();
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  const handlePull = async (): Promise<void> => {
    if (!activeProject || opBusy) return;
    opBusy = 'Pulling...';
    try {
      const res = await Pull(activeProject.id, workDir, repoInfo?.defaultRemote || '', repoInfo?.branch || '');
      notify('ok', res.summary || 'Pulled changes');
      await refreshAll();
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  const handlePush = async (forceWithLease = false): Promise<void> => {
    if (!activeProject || opBusy) return;
    opBusy = forceWithLease ? 'Force pushing...' : 'Pushing...';
    try {
      const res = await Push(
        activeProject.id,
        workDir,
        repoInfo?.defaultRemote || 'origin',
        repoInfo?.branch || '',
        false,
        forceWithLease,
      );
      notify('ok', res.summary || 'Pushed branch');
      await refreshAll();
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  const handleAddRemote = async (e: Event): Promise<void> => {
    e.preventDefault();
    if (!activeProject || !remoteUrlInput.trim() || opBusy) return;
    opBusy = 'Linking remote...';
    try {
      await AddRemote(activeProject.id, workDir, 'origin', remoteUrlInput.trim());
      remoteUrlInput = '';
      linkRemoteOpen = false;
      notify('ok', 'Configured origin remote');
      await refreshAll();
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  const handlePublishGitHub = async (e: Event): Promise<void> => {
    e.preventDefault();
    if (!activeProject || !publishRepoName.trim() || opBusy) return;
    opBusy = 'Publishing to GitHub...';
    try {
      const res = await CreateGitHubRepo(
        activeProject.id,
        workDir,
        publishRepoName.trim(),
        publishRepoDesc.trim(),
        publishPrivate,
      );
      publishGhOpen = false;
      notify('ok', res.summary || 'Published repository to GitHub');
      await refreshAll();
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  // --- Changes Tab ---
  const loadChanges = async (): Promise<void> => {
    if (!activeProject) return;
    try {
      const [st, stList] = await Promise.all([
        GetStatus(activeProject.id, workDir),
        ListStashes(activeProject.id, workDir).catch(() => []),
      ]);
      wtStatus = st ?? null;
      stashes = stList ?? [];

      const files = st?.files ?? [];
      if (files.length === 0) {
        selectedFile = null;
        activeFileDiff = null;
        return;
      }
      // Keep selection if still present, otherwise pick the first file.
      const stillPresent =
        selectedFile &&
        files.some(
          (f) =>
            f.path === selectedFile!.path &&
            (selectedFile!.staged ? f.staged : f.unstaged || f.untracked),
        );
      if (stillPresent && selectedFile) {
        await loadFileDiff(selectedFile.path, selectedFile.staged);
      } else {
        const first = files[0];
        const staged = first.staged && !first.unstaged && !first.untracked;
        await selectChangedFile(first.path, staged);
      }
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    }
  };

  const selectChangedFile = async (path: string, staged: boolean): Promise<void> => {
    selectedFile = { path, staged };
    await loadFileDiff(path, staged);
  };

  const loadFileDiff = async (path: string, staged: boolean): Promise<void> => {
    if (!activeProject) return;
    loadingDiff = true;
    try {
      activeFileDiff = await GetFileDiff(activeProject.id, workDir, path, staged);
    } catch (err) {
      activeFileDiff = null;
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      loadingDiff = false;
    }
  };

  const stagePaths = async (paths: string[]): Promise<void> => {
    if (!activeProject) return;
    try {
      await StageFiles(activeProject.id, workDir, paths);
      await refreshChangesOnly();
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    }
  };

  const unstagePaths = async (paths: string[]): Promise<void> => {
    if (!activeProject) return;
    try {
      await UnstageFiles(activeProject.id, workDir, paths);
      await refreshChangesOnly();
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    }
  };

  const handleDiscardFile = (file: FileChange): void => {
    if (!activeProject) return;
    const projId = activeProject.id;
    const wd = workDir;
    confirmDialog = {
      title: file.untracked ? 'DELETE UNTRACKED FILE' : 'DISCARD CHANGES',
      message: file.untracked
        ? 'Permanently delete this untracked file from disk? This cannot be undone.'
        : 'Revert all uncommitted changes in this file? This cannot be undone.',
      detailPath: file.path,
      confirmLabel: file.untracked ? 'DELETE FILE' : 'DISCARD',
      busyLabel: file.untracked ? 'DELETING...' : 'DISCARDING...',
      tone: 'danger',
      onConfirm: async () => {
        try {
          await DiscardFile(projId, wd, file.path, file.untracked);
          notify('ok', `Discarded ${file.path}`);
          await refreshChangesOnly();
        } catch (err) {
          notify('err', err instanceof Error ? err.message : String(err));
        }
      },
    };
  };

  const syncCommitInputHeight = (): void => {
    const el = commitInputEl;
    if (!el) return;
    el.style.height = 'auto';
    const maxH = 240;
    const next = Math.min(el.scrollHeight, maxH);
    el.style.height = `${next}px`;
    el.style.overflowY = el.scrollHeight > maxH ? 'auto' : 'hidden';
  };

  $effect(() => {
    void commitMessage;
    void changesRailWidth;
    syncCommitInputHeight();
  });

  const handleCommit = async (andPush: boolean): Promise<void> => {
    if (!activeProject || opBusy) return;
    const fullMsg = commitMessage.trim();
    if (!fullMsg) {
      notify('err', 'Enter a commit message.');
      return;
    }
    opBusy = andPush ? 'Committing & pushing...' : 'Committing...';
    try {
      // If nothing staged yet, auto-stage all changes for smooth flow.
      if (stagedFiles.length === 0 && unstagedFiles.length > 0) {
        await StageFiles(activeProject.id, workDir, []);
      }
      await Commit(activeProject.id, workDir, fullMsg, false);
      commitMessage = '';
      if (andPush && repoInfo?.remotes?.length) {
        const res = await Push(activeProject.id, workDir, repoInfo.defaultRemote || 'origin', repoInfo.branch || '', false, false);
        notify('ok', res.summary || 'Committed and pushed');
      } else {
        notify('ok', 'Committed changes');
      }
      await refreshChangesOnly();
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  const handleStashSave = async (): Promise<void> => {
    if (!activeProject || opBusy) return;
    opBusy = 'Stashing...';
    try {
      await StashSave(activeProject.id, workDir, stashMessage.trim(), true);
      stashMessage = '';
      notify('ok', 'Saved changes to stash');
      await refreshChangesOnly();
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  const handleStashPop = async (ref: string): Promise<void> => {
    if (!activeProject || opBusy) return;
    opBusy = 'Applying stash...';
    try {
      await StashPop(activeProject.id, workDir, ref);
      notify('ok', `Applied ${ref}`);
      await refreshChangesOnly();
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  const handleStashDrop = async (ref: string): Promise<void> => {
    if (!activeProject) return;
    try {
      await StashDrop(activeProject.id, workDir, ref);
      notify('ok', `Dropped ${ref}`);
      await loadChanges();
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    }
  };

  // --- Pull Requests Tab ---
  const loadPRs = async (): Promise<void> => {
    if (!activeProject) return;
    loadingPRs = true;
    try {
      const gh = await ensureGitHubStatus();
      if (!gh?.authenticated || !gh?.hasRemote) return;
      prs = (await ListPullRequests(activeProject.id, workDir, prStateFilter)) ?? [];
      if (selectedPRNumber && !prs.some((p) => p.number === selectedPRNumber)) {
        selectedPRNumber = null;
        prDetail = null;
      }
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      loadingPRs = false;
    }
  };

  const selectPR = async (num: number): Promise<void> => {
    if (!activeProject) return;
    selectedPRNumber = num;
    prDetailSubTab = 'conversation';
    loadingPRDetail = true;
    try {
      prDetail = await GetPullRequestDetail(activeProject.id, workDir, num);
    } catch (err) {
      prDetail = null;
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      loadingPRDetail = false;
    }
  };

  const handleCreatePR = async (e: Event): Promise<void> => {
    e.preventDefault();
    if (!activeProject || !newPRTitle.trim() || opBusy) return;
    opBusy = 'Creating pull request...';
    try {
      const created = await CreatePullRequest(activeProject.id, workDir, {
        title: newPRTitle.trim(),
        body: newPRBody.trim(),
        baseBranch: newPRBase.trim() || ghStatus?.repo?.defaultBranch || 'main',
        headBranch: newPRHead.trim() || repoInfo?.branch || '',
        draft: newPRDraft,
        autoPush: newPRAutoPush,
      });
      newPROpen = false;
      newPRTitle = '';
      newPRBody = '';
      notify('ok', `Created PR #${created.number || ''} ${created.title}`);
      await loadPRs();
      if (created.number) await selectPR(created.number);
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  const handleMergePR = (num: number): void => {
    if (!activeProject || opBusy) return;
    const projId = activeProject.id;
    const wd = workDir;
    const method = prMergeMethod;
    const delBranch = prDeleteBranch;
    confirmDialog = {
      title: `MERGE PR #${num}`,
      message: `Merge pull request #${num} using ${method}${delBranch ? ' and delete the head branch' : ''}?`,
      confirmLabel: 'MERGE PR',
      busyLabel: 'MERGING...',
      tone: 'primary',
      onConfirm: async () => {
        opBusy = `Merging PR #${num}...`;
        try {
          const res = await MergePullRequest(projId, wd, num, method, delBranch);
          notify('ok', res.summary || `Merged PR #${num}`);
          await loadPRs();
          await selectPR(num);
        } catch (err) {
          notify('err', err instanceof Error ? err.message : String(err));
        } finally {
          opBusy = '';
        }
      },
    };
  };

  const handleTogglePRState = async (pr: PullRequestSummary): Promise<void> => {
    if (!activeProject || opBusy) return;
    opBusy = pr.state === 'OPEN' ? `Closing PR #${pr.number}...` : `Reopening PR #${pr.number}...`;
    try {
      if (pr.state === 'OPEN') {
        await ClosePullRequest(activeProject.id, workDir, pr.number);
        notify('ok', `Closed PR #${pr.number}`);
      } else {
        await ReopenPullRequest(activeProject.id, workDir, pr.number);
        notify('ok', `Reopened PR #${pr.number}`);
      }
      await loadPRs();
      await selectPR(pr.number);
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  const handleCheckoutPR = async (num: number): Promise<void> => {
    if (!activeProject || opBusy) return;
    opBusy = `Checking out PR #${num}...`;
    try {
      const res = await CheckoutPullRequest(activeProject.id, workDir, num);
      notify('ok', res.summary || `Checked out PR #${num}`);
      await refreshAll();
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  const handleCommentPR = async (e: Event): Promise<void> => {
    e.preventDefault();
    if (!activeProject || !selectedPRNumber || !prCommentDraft.trim() || opBusy) return;
    opBusy = 'Posting comment...';
    try {
      await CommentPullRequest(activeProject.id, workDir, selectedPRNumber, prCommentDraft.trim());
      prCommentDraft = '';
      notify('ok', 'Comment posted');
      await selectPR(selectedPRNumber);
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  // --- Issues Tab ---
  const loadIssues = async (): Promise<void> => {
    if (!activeProject) return;
    loadingIssues = true;
    try {
      const gh = await ensureGitHubStatus();
      if (!gh?.authenticated || !gh?.hasRemote) return;
      issues = (await ListGitHubIssues(activeProject.id, workDir, issueStateFilter)) ?? [];
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      loadingIssues = false;
    }
  };

  const selectIssue = async (num: number): Promise<void> => {
    if (!activeProject) return;
    selectedIssueNumber = num;
    loadingIssueDetail = true;
    try {
      issueDetail = await GetGitHubIssueDetail(activeProject.id, workDir, num);
    } catch (err) {
      issueDetail = null;
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      loadingIssueDetail = false;
    }
  };

  const handleCreateIssue = async (e: Event): Promise<void> => {
    e.preventDefault();
    if (!activeProject || !newIssueTitle.trim() || opBusy) return;
    opBusy = 'Creating issue...';
    try {
      const labels = newIssueLabels
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean);
      const created = await CreateGitHubIssue(activeProject.id, workDir, newIssueTitle.trim(), newIssueBody.trim(), labels);
      newIssueOpen = false;
      newIssueTitle = '';
      newIssueBody = '';
      newIssueLabels = '';
      notify('ok', `Created issue #${created.number || ''}`);
      await loadIssues();
      if (created.number) await selectIssue(created.number);
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  const handleCommentIssue = async (e: Event): Promise<void> => {
    e.preventDefault();
    if (!activeProject || !selectedIssueNumber || !issueCommentDraft.trim() || opBusy) return;
    opBusy = 'Posting comment...';
    try {
      await CommentGitHubIssue(activeProject.id, workDir, selectedIssueNumber, issueCommentDraft.trim());
      issueCommentDraft = '';
      notify('ok', 'Comment posted');
      await selectIssue(selectedIssueNumber);
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  const handleToggleIssueState = async (issue: GitHubIssueSummary): Promise<void> => {
    if (!activeProject || opBusy) return;
    const nextState = issue.state === 'OPEN' ? 'closed' : 'open';
    opBusy = 'Updating issue...';
    try {
      await SetGitHubIssueState(activeProject.id, workDir, issue.number, nextState);
      notify('ok', `Issue #${issue.number} ${nextState === 'open' ? 'reopened' : 'closed'}`);
      await loadIssues();
      await selectIssue(issue.number);
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  const handleImportIssueAsTicket = async (detail: GitHubIssueDetail): Promise<void> => {
    if (!activeProject || opBusy) return;
    opBusy = 'Creating Steel ticket...';
    try {
      await CreateTicket({
        projectId: activeProject.id,
        parentId: null,
        title: `#${detail.issue.number} ${detail.issue.title}`,
        status: TicketStatus.StatusTodo,
        importance: TicketImportance.ImportanceImportant,
        urgency: TicketUrgency.UrgencyThisWeek,
        description: detail.body || '',
        documentation: `GitHub Issue: ${detail.issue.url}`,
        context: `Imported from GitHub issue #${detail.issue.number} (${detail.issue.url})`,
      });
      onTicketsChanged?.();
      notify('ok', `Imported issue #${detail.issue.number} as Steel ticket`);
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };

  // --- Actions & Releases Tab ---
  const loadActionsAndReleases = async (): Promise<void> => {
    if (!activeProject) return;
    loadingActions = true;
    try {
      const gh = await ensureGitHubStatus();
      if (!gh?.authenticated || !gh?.hasRemote) return;
      const [runs, rels] = await Promise.all([
        ListWorkflowRuns(activeProject.id, workDir, actionsBranchFilter, 25).catch(() => []),
        ListReleases(activeProject.id, workDir, 15).catch(() => []),
      ]);
      workflowRuns = runs ?? [];
      releases = rels ?? [];
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      loadingActions = false;
    }
  };

  const handleRerunWorkflow = async (runId: number, failedOnly: boolean): Promise<void> => {
    if (!activeProject || opBusy) return;
    opBusy = 'Triggering rerun...';
    try {
      const res = await RerunWorkflowRun(activeProject.id, workDir, runId, failedOnly);
      notify('ok', res.summary || 'Re-triggered workflow');
      await loadActionsAndReleases();
    } catch (err) {
      notify('err', err instanceof Error ? err.message : String(err));
    } finally {
      opBusy = '';
    }
  };
</script>

<section class="git-page" aria-label="Git and GitHub workspace">
  <header class="git-header">
    <div class="header-left">
      <ProjectSelector
        {projects}
        {selectedProjectId}
        open={true}
        inline
        horizontal
        onSelect={onSelectProject}
      />

      {#if activeProject && repoInfo?.isGitRepo}
        <span class="head-sep" aria-hidden="true">/</span>
        <GitBranchSelector
          projectId={activeProject.id}
          {workDir}
          revision={gitRevision}
          onWorkDirChange={(nextWd) => {
            workDir = nextWd;
            void refreshAll();
          }}
        />
      {/if}

      {#if repoInfo?.hasGitHubRemote}
        <button
          type="button"
          class="gh-pill"
          title="Open repository on GitHub"
          onclick={() => void OpenExternalURL(repoInfo!.githubUrl)}
        >
          <svg viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
            <path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.013 8.013 0 0016 8c0-4.42-3.58-8-8-8z"/>
          </svg>
          <span>{repoInfo.githubOwner}/{repoInfo.githubRepo}</span>
          {#if ghStatus?.repo?.isPrivate}
            <span class="vis-tag">PRIVATE</span>
          {/if}
        </button>
      {/if}
    </div>

    {#if repoInfo?.isGitRepo}
      <div class="header-actions">
        {#if opBusy}
          <span class="operation-status" role="status">{opBusy}</span>
        {/if}
        {#if (repoInfo.remotes?.length ?? 0) > 0}
          <IconButton led="nav" icon="fetch" label="Fetch" disabled={Boolean(opBusy)} onclick={() => void handleFetch()} />
          <IconButton led="nav" icon="pull" label="Pull" count={repoInfo.behind}
            disabled={Boolean(opBusy)} onclick={() => void handlePull()} />
          <IconButton led="nav" icon="push" label="Push" count={repoInfo.ahead}
            disabled={Boolean(opBusy)} onclick={() => void handlePush(false)} />
        {/if}
        <IconButton
          led="nav"
          icon="refresh"
          label={loadingRepo ? 'Syncing repository…' : 'Refresh repository'}
          busy={loadingRepo}
          disabled={loadingRepo || Boolean(opBusy)}
          onclick={() => void refreshAll()}
        />
      </div>
    {/if}
  </header>

  {#if banner}
    <div class="toast-bar {banner.tone}">
      <span>{banner.text}</span>
      <button type="button" class="toast-close" onclick={() => (banner = null)}>×</button>
    </div>
  {/if}

  {#if !activeProject}
    <div class="center-empty">
      <h3>No project selected</h3>
      <p>Create or select a project to inspect git branches, worktrees, diffs, and GitHub pull requests.</p>
    </div>
  {:else if repoInfo && !repoInfo.isGitRepo}
    <div class="center-empty">
      <div class="empty-card">
        <span class="empty-kicker">LOCAL REPOSITORY</span>
        <h3>{activeProject.name} is not a Git repository yet</h3>
        <p>Initialize Git in <code>{activeProject.folder}</code> to track branches, create isolated worktrees, view diffs, and connect to GitHub.</p>
        <button type="button" class="act-btn primary lg" disabled={Boolean(opBusy)} onclick={() => void handleInitRepo()}>
          {opBusy || 'INITIALIZE GIT REPOSITORY'}
        </button>
      </div>
    </div>
  {:else if repoInfo?.isGitRepo}
    <!-- Optional Remote / GitHub Onboarding Strip when no remote is linked -->
    {#if (repoInfo.remotes?.length ?? 0) === 0}
      <div class="remote-strip">
        <div class="remote-strip-left">
          <span>No remote configured yet. Link a GitHub URL or publish this repo directly to GitHub.</span>
        </div>
        <div class="remote-strip-actions">
          <button
            type="button"
            class="act-btn"
            onclick={() => {
              linkRemoteOpen = !linkRemoteOpen;
              publishGhOpen = false;
            }}
          >
            LINK REMOTE
          </button>
          <button
            type="button"
            class="act-btn primary"
            onclick={() => {
              publishGhOpen = !publishGhOpen;
              linkRemoteOpen = false;
              publishRepoName = sanitizeBranchInput(activeProject.name);
            }}
          >
            PUBLISH TO GITHUB
          </button>
        </div>
      </div>

      {#if linkRemoteOpen}
        <form class="inline-panel" onsubmit={handleAddRemote}>
          <input
            type="text"
            class="metal-input"
            placeholder="https://github.com/owner/repo.git"
            bind:value={remoteUrlInput}
          />
          <IconButton type="submit" icon="save" label="Save origin" disabled={!remoteUrlInput.trim() || Boolean(opBusy)} />
        </form>
      {/if}

      {#if publishGhOpen}
        <form class="inline-panel" onsubmit={handlePublishGitHub}>
          <input type="text" class="metal-input" placeholder="Repository name" bind:value={publishRepoName} />
          <input type="text" class="metal-input" placeholder="Description (optional)" bind:value={publishRepoDesc} />
          <label class="chk-lbl">
            <input type="checkbox" bind:checked={publishPrivate} />
            Private
          </label>
          <button type="submit" class="act-btn primary" disabled={!publishRepoName.trim() || Boolean(opBusy)}>
            CREATE & PUSH
          </button>
        </form>
      {/if}
    {/if}

    <!-- Tab Navigation -->
    <nav class="repo-tabs" aria-label="Repository sections">
      <button type="button" class="rtab" class:active={tab === 'changes'} onclick={() => switchTab('changes')}>
        CHANGES
      </button>
      <button type="button" class="rtab" class:active={tab === 'prs'} onclick={() => switchTab('prs')}>
        PULL REQUESTS
      </button>
      <button type="button" class="rtab" class:active={tab === 'issues'} onclick={() => switchTab('issues')}>
        ISSUES
      </button>
      <button type="button" class="rtab" class:active={tab === 'actions'} onclick={() => switchTab('actions')}>
        ACTIONS
      </button>
    </nav>

    <!-- Tab Panels -->
    {#snippet changeTree(nodes: ChangeTreeNode<FileChange>[], staged: boolean, depth: number)}
      {#each nodes as node (node.kind === 'folder' ? `d:${node.key}` : `f:${node.key}`)}
        {#if node.kind === 'folder'}
          {@const collapsed = isFolderCollapsed(staged, node.key)}
          <div class="folder-row" style="padding-left: {4 + depth * 13}px">
            <button
              type="button"
              class="folder-pick"
              aria-expanded={!collapsed}
              title={node.key}
              onclick={() => toggleFolder(staged, node.key)}
            >
              <svg class="folder-chev" class:open={!collapsed} viewBox="0 0 12 12" fill="none" aria-hidden="true">
                <path d="M4.25 2.5L7.75 6L4.25 9.5" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round" />
              </svg>
              <svg class="folder-ico" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                <path d="M1.75 3.75A1.25 1.25 0 013 2.5h3.15c.35 0 .68.15.92.41l.86.93c.24.26.57.41.92.41H13A1.25 1.25 0 0114.25 5.5v6.75A1.25 1.25 0 0113 13.5H3a1.25 1.25 0 01-1.25-1.25V3.75z" stroke="currentColor" stroke-width="1.2" stroke-linejoin="round" />
              </svg>
              <span class="folder-name">{node.label}</span>
            </button>
            {#if staged}
              <button
                type="button"
                class="row-ico"
                title={`Unstage ${node.key}`}
                onclick={() => void unstagePaths(node.filePaths)}
              >
                −
              </button>
            {:else}
              <button
                type="button"
                class="row-ico"
                title={`Stage ${node.key}`}
                onclick={() => void stagePaths(node.filePaths)}
              >
                +
              </button>
            {/if}
          </div>
          {#if !collapsed}
            {@render changeTree(node.children, staged, depth + 1)}
          {/if}
        {:else}
          {@const f = node.file}
          {@const m = fileStatusMeta(f.status)}
          {@const openFileComments = openCommentCountForPath(openCommentsByFile, f.path)}
          <div
            class="file-row"
            class:selected={selectedFile?.path === f.path && Boolean(selectedFile?.staged) === staged}
            style="padding-left: {4 + depth * 13}px"
          >
            <button type="button" class="file-pick" onclick={() => void selectChangedFile(f.path, staged)}>
              <span class="st-tag" style="color: {m.color}">{m.short}</span>
              <span class="f-path" title={f.path}>{node.name}</span>
              {#if openFileComments > 0}
                <span class="file-c-badge" title={`${openFileComments} open agent comment${openFileComments === 1 ? '' : 's'}`}>
                  {openFileComments}
                </span>
              {/if}
            </button>
            {#if staged}
              <button type="button" class="row-ico" title="Unstage" onclick={() => void unstagePaths([f.path])}>−</button>
            {:else}
              <button type="button" class="row-ico" title="Stage" onclick={() => void stagePaths([f.path])}>+</button>
              <button type="button" class="row-ico danger" title="Discard" onclick={() => void handleDiscardFile(f)}>×</button>
            {/if}
          </div>
        {/if}
      {/each}
    {/snippet}

    {#snippet splitResizer(kind: 'changes' | 'wide', label: string)}
      {@const curWidth = kind === 'changes' ? changesRailWidth : wideRailWidth}
      {@const minWidth = kind === 'changes' ? 180 : 220}
      <!-- svelte-ignore a11y_no_noninteractive_tabindex, a11y_no_noninteractive_element_interactions -->
      <div
        class="split-resizer"
        class:active={activeResize?.kind === kind}
        role="separator"
        aria-orientation="vertical"
        aria-label={label}
        aria-valuenow={curWidth}
        aria-valuemin={minWidth}
        aria-valuemax={640}
        tabindex="0"
        title="Drag to resize · Double-click to reset"
        onpointerdown={(e) => startRailResize(kind, e)}
        onpointermove={moveRailResize}
        onpointerup={endRailResize}
        onpointercancel={endRailResize}
        ondblclick={() => resetRailWidth(kind)}
        onkeydown={(e) => {
          if (e.key === 'ArrowLeft') {
            e.preventDefault();
            nudgeRailWidth(kind, -16, e.currentTarget);
          } else if (e.key === 'ArrowRight') {
            e.preventDefault();
            nudgeRailWidth(kind, 16, e.currentTarget);
          } else if (e.key === 'Home') {
            e.preventDefault();
            resetRailWidth(kind);
          }
        }}
      ></div>
    {/snippet}

    <div class="git-body">
      {#if tab === 'changes'}
        <div class="split-layout" class:resizing={activeResize !== null}>
          <aside class="side-rail" style="width: {changesRailWidth}px; flex-basis: {changesRailWidth}px;">
            <!-- Commit Box -->
            <div class="rail-section commit-box">
              <div class="rail-head"><span>COMMIT</span></div>
              <textarea
                bind:this={commitInputEl}
                class="metal-textarea commit-msg-input"
                rows="1"
                placeholder="Commit message..."
                bind:value={commitMessage}
                oninput={syncCommitInputHeight}
                onkeydown={(e) => {
                  if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
                    e.preventDefault();
                    void handleCommit(false);
                  }
                }}
              ></textarea>
              <div class="commit-btns">
                <IconButton
                  icon="commit"
                  label="Commit (Ctrl+Enter)"
                  disabled={Boolean(opBusy) || !commitMessage.trim()}
                  onclick={() => void handleCommit(false)}
                />
                {#if (repoInfo.remotes?.length ?? 0) > 0}
                  <IconButton
                    icon="commitPush"
                    label="Commit and push"
                    disabled={Boolean(opBusy) || !commitMessage.trim()}
                    onclick={() => void handleCommit(true)}
                  />
                {/if}
              </div>
            </div>

            <div class="rail-section">
              <div class="rail-head">
                <span>STAGED</span>
                {#if stagedFiles.length > 0}
                  <IconButton compact icon="remove" label="Unstage all changes" onclick={() => void unstagePaths([])} />
                {/if}
              </div>
              {#if stagedFiles.length === 0}
                <div class="rail-empty">No staged files</div>
              {:else}
                <div class="file-tree">
                  {@render changeTree(stagedTree, true, 0)}
                </div>
              {/if}
            </div>

            <div class="rail-section">
              <div class="rail-head">
                <span>CHANGES</span>
                {#if unstagedFiles.length > 0}
                  <IconButton compact icon="add" label="Stage all changes" onclick={() => void stagePaths([])} />
                {/if}
              </div>
              {#if unstagedFiles.length === 0}
                <div class="rail-empty">Working tree clean</div>
              {:else}
                <div class="file-tree">
                  {@render changeTree(unstagedTree, false, 0)}
                </div>
              {/if}
            </div>

            <!-- Local Agent Comments -->
            <div class="rail-section comments-section">
              <div class="rail-toggle-row">
                <button
                  type="button"
                  class="rail-toggle"
                  class:open={commentsExpanded}
                  aria-expanded={commentsExpanded}
                  onclick={() => (commentsCollapsedOverride = commentsExpanded)}
                >
                  <svg class="rail-chev" class:open={commentsExpanded} viewBox="0 0 12 12" fill="none" aria-hidden="true">
                    <path d="M4.25 2.5L7.75 6L4.25 9.5" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round" />
                  </svg>
                  <span>AGENT COMMENTS</span>
                  {#if openChangesComments.length > 0}
                    <span class="rail-count-pill">{openChangesComments.length}</span>
                  {/if}
                </button>
                {#if commentsExpanded && resolvedChangesComments.length > 0}
                  <div class="comments-rail-controls">
                    <button
                      type="button"
                      class="rail-mini-toggle"
                      class:active={showResolvedComments}
                      title={showResolvedComments ? 'Show open comments only' : 'Include resolved comments'}
                      onclick={() => (showResolvedComments = !showResolvedComments)}
                    >
                      {showResolvedComments ? 'ALL' : `+${resolvedChangesComments.length}`}
                    </button>
                    <IconButton
                      compact
                      icon="clear"
                      label="Clear resolved comments"
                      onclick={() => void handleClearResolvedGitComments()}
                    />
                  </div>
                {/if}
              </div>

              {#if commentsExpanded}
                {#if visibleSidebarComments.length === 0}
                  <div class="rail-empty">
                    {resolvedChangesComments.length > 0
                      ? 'All comments resolved'
                      : 'Hover any diff line and click + to add a comment for agents'}
                  </div>
                {:else}
                  <div class="comments-rail-list">
                    {#each visibleSidebarComments as c (c.id)}
                      {@const split = splitDisplayPath(c.filePath)}
                      {@const isResolved = c.status === 'resolved'}
                      <div class="comment-rail-row" class:resolved={isResolved}>
                        <button
                          type="button"
                          class="comment-rail-pick"
                          title={`${c.filePath} (${formatCommentAnchor(c)})\n${c.body}`}
                          onclick={() => void jumpToComment(c)}
                        >
                          <div class="comment-rail-top">
                            <span class="rail-c-dot" class:resolved={isResolved} aria-hidden="true"></span>
                            <span class="comment-rail-file">{split.name}</span>
                            <span class="comment-rail-anchor">{formatCommentAnchor(c)}</span>
                          </div>
                          <div class="comment-rail-body">{compactCommentSnippet(c.body, 74)}</div>
                          {#if isResolved && c.resolutionNote}
                            <div class="comment-rail-res">
                              {c.resolvedBy === 'agent' ? 'Agent: ' : ''}{compactCommentSnippet(c.resolutionNote, 66)}
                            </div>
                          {/if}
                        </button>
                        <div class="comment-rail-acts">
                          {#if isResolved}
                            <IconButton
                              compact
                              icon="reset"
                              label="Reopen comment"
                              onclick={() => void handleReopenGitComment(c.id)}
                            />
                          {:else}
                            <IconButton
                              compact
                              icon="resolve"
                              label="Resolve comment"
                              onclick={() => void handleResolveGitComment(c.id)}
                            />
                          {/if}
                          <button
                            type="button"
                            class="row-ico danger"
                            title="Delete comment"
                            onclick={() => void handleDeleteGitComment(c.id)}
                          >
                            ×
                          </button>
                        </div>
                      </div>
                    {/each}
                  </div>
                {/if}
              {/if}
            </div>

            <!-- Stashes (collapsed by default) -->
            <div class="rail-section stash-section">
              <button
                type="button"
                class="rail-toggle"
                class:open={stashesOpen}
                aria-expanded={stashesOpen}
                onclick={() => (stashesOpen = !stashesOpen)}
              >
                <svg class="rail-chev" class:open={stashesOpen} viewBox="0 0 12 12" fill="none" aria-hidden="true">
                  <path d="M4.25 2.5L7.75 6L4.25 9.5" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round" />
                </svg>
                <span>STASHES</span>
              </button>

              {#if stashesOpen}
                <form
                  class="stash-create"
                  onsubmit={(e) => {
                    e.preventDefault();
                    if ((repoInfo?.changedCount ?? 0) > 0 && !opBusy) {
                      void handleStashSave();
                    }
                  }}
                >
                  <input
                    type="text"
                    class="metal-input sm"
                    placeholder="Stash message..."
                    bind:value={stashMessage}
                  />
                  <IconButton
                    type="submit"
                    icon="stash"
                    label="Stash changes"
                    disabled={repoInfo.changedCount === 0 || Boolean(opBusy)}
                  />
                </form>

                {#if stashes.length === 0}
                  <div class="rail-empty">No stashes</div>
                {:else}
                  <div class="stash-list">
                    {#each stashes as s (s.ref)}
                      {@const parsed = parseStashSummary(s.message, s.ref)}
                      <div class="stash-row" title={`${s.ref} — ${s.message}${s.date ? ` (${s.date})` : ''}`}>
                        <div class="stash-info">
                          <span class="stash-msg">{parsed.summary}</span>
                          <span class="stash-meta">
                            {#if parsed.branch}<span class="stash-branch">{parsed.branch}</span>{/if}
                            {#if parsed.branch && s.date}<span class="stash-sep">·</span>{/if}
                            {#if s.date}<span class="stash-date">{s.date}</span>{/if}
                            {#if !parsed.branch && !s.date}<span class="stash-date">{parsed.index}</span>{/if}
                          </span>
                        </div>
                        <div class="stash-actions">
                          <IconButton
                            compact
                            icon="pop"
                            label={`Pop ${s.ref}`}
                            onclick={() => void handleStashPop(s.ref)}
                          />
                          <button
                            type="button"
                            class="row-ico danger"
                            title={`Drop ${s.ref}`}
                            onclick={() => void handleStashDrop(s.ref)}
                          >
                            ×
                          </button>
                        </div>
                      </div>
                    {/each}
                  </div>
                {/if}
              {/if}
            </div>
          </aside>

          {@render splitResizer('changes', 'Resize changes sidebar')}

          <main class="main-pane">
            {#if loadingDiff}
              <div class="pane-msg">Loading diff...</div>
            {:else if activeFileDiff}
              <GitDiffViewer
                diffs={[activeFileDiff]}
                collapsible={false}
                commentable={true}
                comments={changesComments}
                {focusedCommentId}
                onCreateComment={(draft) => handleCreateGitComment(draft, 0)}
                onUpdateComment={handleUpdateGitComment}
                onResolveComment={handleResolveGitComment}
                onReopenComment={handleReopenGitComment}
                onDeleteComment={handleDeleteGitComment}
              />
            {:else}
              <div class="pane-msg">
                {wtStatus?.files?.length ? 'Select a changed file to view its diff.' : 'Working tree is clean - no uncommitted changes.'}
              </div>
            {/if}
          </main>
        </div>

      {:else if tab === 'prs'}
        {#if !ghStatus}
          <div class="pane-msg">Checking GitHub status...</div>
        {:else if !ghStatus.ghInstalled || !ghStatus.authenticated || !ghStatus.hasRemote}
          <div class="gh-gate">
            <h3>GitHub Pull Requests</h3>
            {#if !ghStatus?.ghInstalled}
              <p>Install the GitHub CLI (<code>gh</code>) on your system PATH to view, create, review, and merge pull requests directly inside Steel.</p>
            {:else if !ghStatus?.authenticated}
              <p>Sign in with <code>gh auth login</code> in your terminal, then click Refresh.</p>
            {:else}
              <p>Link this project to a GitHub remote (or click <strong>Publish to GitHub</strong> above) to manage Pull Requests.</p>
            {/if}
          </div>
        {:else}
          <div class="gh-toolbar">
            <div class="seg-toggle">
              {#each (['open', 'merged', 'closed', 'all'] as const) as st}
                <button
                  type="button"
                  class="seg-btn"
                  class:active={prStateFilter === st}
                  onclick={() => {
                    prStateFilter = st;
                    void loadPRs();
                  }}
                >
                  {st.toUpperCase()}
                </button>
              {/each}
            </div>
            <IconButton
              icon={newPROpen ? 'close' : 'add'}
              label={newPROpen ? 'Close pull request form' : 'New pull request'}
              aria-expanded={newPROpen}
              onclick={() => {
                newPROpen = !newPROpen;
                if (newPROpen) {
                  newPRBase = ghStatus?.repo?.defaultBranch || 'main';
                  newPRHead = repoInfo?.branch || '';
                }
              }}
            />
          </div>

          {#if newPROpen}
            <form class="create-card" onsubmit={handleCreatePR}>
              <div class="card-head"><span>OPEN PULL REQUEST</span></div>
              <div class="form-row">
                <input type="text" class="metal-input" placeholder="Pull request title" bind:value={newPRTitle} />
              </div>
              <div class="form-row two">
                <input type="text" class="metal-input" placeholder="Base branch (e.g. main)" bind:value={newPRBase} />
                <input type="text" class="metal-input" placeholder="Head branch" bind:value={newPRHead} />
              </div>
              <textarea class="metal-textarea" rows="4" placeholder="Describe your changes (Markdown supported)..." bind:value={newPRBody}></textarea>
              <div class="form-foot">
                <label class="chk-lbl"><input type="checkbox" bind:checked={newPRDraft} /> Draft PR</label>
                <label class="chk-lbl"><input type="checkbox" bind:checked={newPRAutoPush} /> Push branch first</label>
                <IconButton type="submit" icon="send" label="Create pull request" disabled={!newPRTitle.trim() || Boolean(opBusy)} />
              </div>
            </form>
          {/if}

          <div class="split-layout" class:resizing={activeResize !== null}>
            <aside class="side-rail wide" style="width: {wideRailWidth}px; flex-basis: {wideRailWidth}px;">
              {#if loadingPRs}
                <div class="pane-msg">Loading pull requests...</div>
              {:else if prs.length === 0}
                <div class="pane-msg">No {prStateFilter} pull requests.</div>
              {:else}
                {#each prs as pr (pr.number)}
                  {@const st = prStateMeta(pr)}
                  {@const ck = checksStateMeta(pr.checksState)}
                  <button
                    type="button"
                    class="commit-row"
                    class:selected={selectedPRNumber === pr.number}
                    onclick={() => void selectPR(pr.number)}
                  >
                    <div class="cr-top">
                      <span class="st-pill" style="color: {st.color}">{st.short}</span>
                      <span class="cr-subj">#{pr.number} {pr.title}</span>
                    </div>
                    <div class="cr-meta">
                      <span>{pr.author}</span>
                      <span>·</span>
                      <code>{pr.headRefName} → {pr.baseRefName}</code>
                      {#if pr.checksState !== 'NONE'}
                        <span class="mini-ck" style="color: {ck.color}">{ck.short}</span>
                      {/if}
                    </div>
                    <div class="cr-meta">
                      <span class="stat-add">+{pr.additions}</span>
                      <span class="stat-del">-{pr.deletions}</span>
                      <span>· {pr.changedFiles} files · {formatCompactTime(pr.updatedAt)}</span>
                    </div>
                  </button>
                {/each}
              {/if}
            </aside>

            {@render splitResizer('wide', 'Resize pull requests sidebar')}

            <main class="main-pane">
              {#if loadingPRDetail}
                <div class="pane-msg">Loading PR details & diff...</div>
              {:else if prDetail}
                {@const pr = prDetail.pr}
                {@const st = prStateMeta(pr)}
                <div class="detail-head-card">
                  <div class="dh-top">
                    <div class="dh-title-wrap">
                      <span class="st-pill" style="color: {st.color}">{st.short}</span>
                      <h3>#{pr.number} {pr.title}</h3>
                    </div>
                    <div class="dh-actions">
                      <IconButton compact icon="checkout" label="Check out pull request" onclick={() => void handleCheckoutPR(pr.number)} />
                      {#if pr.state === 'OPEN' || pr.state === 'CLOSED'}
                        <IconButton compact danger={pr.state === 'OPEN'} icon={pr.state === 'OPEN' ? 'closePr' : 'reset'}
                          label={pr.state === 'OPEN' ? 'Close pull request' : 'Reopen pull request'}
                          onclick={() => void handleTogglePRState(pr)} />
                      {/if}
                      <IconButton compact icon="external" label="Open pull request on GitHub" onclick={() => void OpenExternalURL(pr.url)} />
                    </div>
                  </div>
                  <div class="dh-stats">
                    <span>{pr.author}</span>
                    <span>wants to merge</span>
                    <code>{pr.headRefName}</code>
                    <span>into</span>
                    <code>{pr.baseRefName}</code>
                    <span class="stat-add">+{pr.additions}</span>
                    <span class="stat-del">-{pr.deletions}</span>
                  </div>

                  {#if pr.state === 'OPEN'}
                    <div class="merge-bar">
                      <select class="metal-select sm" bind:value={prMergeMethod}>
                        <option value="squash">Squash and merge</option>
                        <option value="merge">Create merge commit</option>
                        <option value="rebase">Rebase and merge</option>
                      </select>
                      <label class="chk-lbl"><input type="checkbox" bind:checked={prDeleteBranch} /> Delete branch</label>
                      <IconButton icon="merge" label="Merge pull request" disabled={Boolean(opBusy)} onclick={() => void handleMergePR(pr.number)} />
                    </div>
                  {/if}

                  <div class="subtabs">
                    <button type="button" class="stab" class:active={prDetailSubTab === 'conversation'} onclick={() => (prDetailSubTab = 'conversation')}>
                      CONVERSATION ({prDetail.comments?.length ?? 0})
                    </button>
                    <button type="button" class="stab" class:active={prDetailSubTab === 'files'} onclick={() => (prDetailSubTab = 'files')}>
                      FILES CHANGED ({prDetail.diffs?.length ?? 0})
                      {#if openActivePRCommentsCount > 0}
                        <span class="stab-local-badge" title={`${openActivePRCommentsCount} local agent comment${openActivePRCommentsCount === 1 ? '' : 's'} (not posted to PR)`}>
                          {openActivePRCommentsCount}
                        </span>
                      {/if}
                    </button>
                  </div>
                </div>

                {#if prDetailSubTab === 'conversation'}
                  {#if (prDetail.checks?.length ?? 0) > 0}
                    <div class="checks-card">
                      <div class="card-head"><span>STATUS CHECKS</span></div>
                      <div class="checks-list">
                        {#each prDetail.checks as c}
                          {@const m = workflowRunMeta({ status: c.status, conclusion: c.conclusion })}
                          <div class="check-row">
                            <span class="st-pill" style="color: {m.color}">{m.short}</span>
                            <span class="check-name">{c.name}</span>
                            {#if c.url}
                              <IconButton compact icon="external" label={`Open logs for ${c.name}`} onclick={() => void OpenExternalURL(c.url)} />
                            {/if}
                          </div>
                        {/each}
                      </div>
                    </div>
                  {/if}

                  <div class="md-card">
                    <div class="md-author">{pr.author} · {formatCompactTime(pr.createdAt)}</div>
                    <div class="md-body">{@html renderMarkdown(prDetail.body || '_No description provided._')}</div>
                  </div>

                  {#each prDetail.comments as c}
                    <div class="md-card">
                      <div class="md-author">{c.author} · {formatCompactTime(c.createdAt)}</div>
                      <div class="md-body">{@html renderMarkdown(c.body)}</div>
                    </div>
                  {/each}

                  <form class="comment-form" onsubmit={handleCommentPR}>
                    <textarea class="metal-textarea" rows="3" placeholder="Leave a comment on this pull request..." bind:value={prCommentDraft}></textarea>
                    <div class="form-foot">
                      <IconButton type="submit" icon="send" label="Post comment" disabled={!prCommentDraft.trim() || Boolean(opBusy)} />
                    </div>
                  </form>
                {:else}
                  <GitDiffViewer
                    diffs={prDetail.diffs ?? []}
                    emptyMessage="No file diff available for this PR."
                    commentable={true}
                    localOnlyNotice={true}
                    comments={activePRComments}
                    onCreateComment={(draft) =>
                      handleCreateGitComment(draft, pr.number, pr.headRefName)}
                    onUpdateComment={handleUpdateGitComment}
                    onResolveComment={handleResolveGitComment}
                    onReopenComment={handleReopenGitComment}
                    onDeleteComment={handleDeleteGitComment}
                  />
                {/if}
              {:else}
                <div class="pane-msg">Select a pull request to view checks, discussion, and file diffs.</div>
              {/if}
            </main>
          </div>
        {/if}

      {:else if tab === 'issues'}
        {#if !ghStatus}
          <div class="pane-msg">Checking GitHub status...</div>
        {:else if !ghStatus.ghInstalled || !ghStatus.authenticated || !ghStatus.hasRemote}
          <div class="gh-gate">
            <h3>GitHub Issues</h3>
            <p>Connect a GitHub remote and authenticate with <code>gh auth login</code> to browse, create, comment on, and import GitHub issues into Steel tickets.</p>
          </div>
        {:else}
          <div class="gh-toolbar">
            <div class="seg-toggle">
              {#each (['open', 'closed', 'all'] as const) as st}
                <button
                  type="button"
                  class="seg-btn"
                  class:active={issueStateFilter === st}
                  onclick={() => {
                    issueStateFilter = st;
                    void loadIssues();
                  }}
                >
                  {st.toUpperCase()}
                </button>
              {/each}
            </div>
            <IconButton icon={newIssueOpen ? 'close' : 'add'} label={newIssueOpen ? 'Close issue form' : 'New issue'}
              aria-expanded={newIssueOpen} onclick={() => (newIssueOpen = !newIssueOpen)} />
          </div>

          {#if newIssueOpen}
            <form class="create-card" onsubmit={handleCreateIssue}>
              <div class="card-head"><span>OPEN GITHUB ISSUE</span></div>
              <input type="text" class="metal-input" placeholder="Issue title" bind:value={newIssueTitle} />
              <input type="text" class="metal-input" placeholder="Labels (comma-separated, optional)" bind:value={newIssueLabels} />
              <textarea class="metal-textarea" rows="4" placeholder="Issue details (Markdown)..." bind:value={newIssueBody}></textarea>
              <div class="form-foot">
                <IconButton type="submit" icon="send" label="Create issue" disabled={!newIssueTitle.trim() || Boolean(opBusy)} />
              </div>
            </form>
          {/if}

          <div class="split-layout" class:resizing={activeResize !== null}>
            <aside class="side-rail wide" style="width: {wideRailWidth}px; flex-basis: {wideRailWidth}px;">
              {#if loadingIssues}
                <div class="pane-msg">Loading issues...</div>
              {:else if issues.length === 0}
                <div class="pane-msg">No {issueStateFilter} issues found.</div>
              {:else}
                {#each issues as iss (iss.number)}
                  <button
                    type="button"
                    class="commit-row"
                    class:selected={selectedIssueNumber === iss.number}
                    onclick={() => void selectIssue(iss.number)}
                  >
                    <div class="cr-top">
                      <span class="st-pill {iss.state === 'OPEN' ? 'iss-open' : 'iss-closed'}">{iss.state}</span>
                      <span class="cr-subj">#{iss.number} {iss.title}</span>
                    </div>
                    <div class="cr-meta">
                      <span>{iss.author}</span>
                      <span>·</span>
                      <span>{iss.commentCount} comments</span>
                      <span>·</span>
                      <span>{formatCompactTime(iss.updatedAt)}</span>
                    </div>
                    {#if (iss.labels?.length ?? 0) > 0}
                      <div class="cr-refs">
                        {#each iss.labels as lbl}
                          <span class="ref-pill">{lbl}</span>
                        {/each}
                      </div>
                    {/if}
                  </button>
                {/each}
              {/if}
            </aside>

            {@render splitResizer('wide', 'Resize issues sidebar')}

            <main class="main-pane">
              {#if loadingIssueDetail}
                <div class="pane-msg">Loading issue...</div>
              {:else if issueDetail}
                {@const iss = issueDetail.issue}
                <div class="detail-head-card">
                  <div class="dh-top">
                    <div class="dh-title-wrap">
                      <span class="st-pill {iss.state === 'OPEN' ? 'iss-open' : 'iss-closed'}">{iss.state}</span>
                      <h3>#{iss.number} {iss.title}</h3>
                    </div>
                    <div class="dh-actions">
                      <IconButton compact icon="ticket" label="Import issue as ticket" onclick={() => void handleImportIssueAsTicket(issueDetail!)} />
                      <IconButton compact icon={iss.state === 'OPEN' ? 'resolve' : 'reset'}
                        label={iss.state === 'OPEN' ? 'Close issue' : 'Reopen issue'}
                        onclick={() => void handleToggleIssueState(iss)} />
                      <IconButton compact icon="external" label="Open issue on GitHub" onclick={() => void OpenExternalURL(iss.url)} />
                    </div>
                  </div>
                  <div class="dh-stats">
                    <span>Opened by {iss.author}</span>
                    <span>·</span>
                    <span>{formatCompactTime(iss.createdAt)}</span>
                  </div>
                </div>

                <div class="md-card">
                  <div class="md-body">{@html renderMarkdown(issueDetail.body || '_No description provided._')}</div>
                </div>

                {#each issueDetail.comments as c}
                  <div class="md-card">
                    <div class="md-author">{c.author} · {formatCompactTime(c.createdAt)}</div>
                    <div class="md-body">{@html renderMarkdown(c.body)}</div>
                  </div>
                {/each}

                <form class="comment-form" onsubmit={handleCommentIssue}>
                  <textarea class="metal-textarea" rows="3" placeholder="Add a comment..." bind:value={issueCommentDraft}></textarea>
                  <div class="form-foot">
                    <IconButton type="submit" icon="send" label="Post comment" disabled={!issueCommentDraft.trim() || Boolean(opBusy)} />
                  </div>
                </form>
              {:else}
                <div class="pane-msg">Select an issue to inspect it or import it as a Steel ticket.</div>
              {/if}
            </main>
          </div>
        {/if}

      {:else if tab === 'actions'}
        {#if !ghStatus}
          <div class="pane-msg">Checking GitHub status...</div>
        {:else if !ghStatus.ghInstalled || !ghStatus.authenticated || !ghStatus.hasRemote}
          <div class="gh-gate">
            <h3>GitHub Actions & Releases</h3>
            <p>Connect a GitHub remote and authenticate with <code>gh auth login</code> to monitor CI workflow runs, re-run failed jobs, and inspect releases.</p>
          </div>
        {:else}
          <div class="actions-page">
            <div class="gh-toolbar">
              <div class="compare-controls">
                <span class="ref-lbl">BRANCH</span>
                <select
                  class="metal-select"
                  bind:value={actionsBranchFilter}
                  onchange={() => void loadActionsAndReleases()}
                >
                  <option value="">All branches</option>
                  {#each localBranches as b (b.name)}
                    <option value={b.name}>{b.name}</option>
                  {/each}
                </select>
              </div>
              <IconButton icon="refresh" label={loadingActions ? 'Loading runs…' : 'Refresh runs'}
                busy={loadingActions} disabled={loadingActions} onclick={() => void loadActionsAndReleases()} />
            </div>

            <div class="branches-table-card">
              <div class="card-head"><span>WORKFLOW RUNS</span></div>
              {#if workflowRuns.length === 0}
                <div class="pane-msg">No GitHub Actions runs found.</div>
              {:else}
                <div class="br-rows">
                  {#each workflowRuns as r (r.id)}
                    {@const m = workflowRunMeta(r)}
                    <div class="br-row">
                      <div class="br-left">
                        <span class="st-pill" style="color: {m.color}">{m.short}</span>
                        <span class="br-name">{r.displayTitle || r.name}</span>
                        <span class="tag muted">{r.workflowName}</span>
                        <span class="tag wt">{r.headBranch}</span>
                        <span class="sha-pill">{r.headSha}</span>
                      </div>
                      <div class="br-right">
                        <span class="br-date">{formatCompactTime(r.updatedAt)}</span>
                        {#if r.conclusion === 'failure'}
                          <IconButton compact icon="retryFailed" label="Rerun failed jobs" onclick={() => void handleRerunWorkflow(r.id, true)} />
                        {/if}
                        <IconButton compact icon="reset" label="Rerun all jobs" onclick={() => void handleRerunWorkflow(r.id, false)} />
                        <IconButton compact icon="external" label="Open workflow run on GitHub" onclick={() => void OpenExternalURL(r.url)} />
                      </div>
                    </div>
                  {/each}
                </div>
              {/if}
            </div>

            <div class="branches-table-card">
              <div class="card-head"><span>RELEASES</span></div>
              {#if releases.length === 0}
                <div class="pane-msg">No GitHub releases published yet.</div>
              {:else}
                <div class="br-rows">
                  {#each releases as rel (rel.tagName)}
                    <div class="br-row">
                      <div class="br-left">
                        <span class="sha-pill">{rel.tagName}</span>
                        <span class="br-name">{rel.name || rel.tagName}</span>
                        {#if rel.isLatest}<span class="tag ok">LATEST</span>{/if}
                        {#if rel.isPrerelease}<span class="tag warn">PRE-RELEASE</span>{/if}
                        {#if rel.isDraft}<span class="tag muted">DRAFT</span>{/if}
                      </div>
                      <div class="br-right">
                        <span class="br-date">{formatCompactTime(rel.publishedAt)}</span>
                        <IconButton compact icon="external" label={`Open release ${rel.tagName} on GitHub`} onclick={() => void OpenExternalURL(rel.url)} />
                      </div>
                    </div>
                  {/each}
                </div>
              {/if}
            </div>
          </div>
        {/if}
      {/if}
    </div>
  {/if}

  {#if confirmDialog}
    {@const dlg = confirmDialog}
    <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
    <div
      class="git-confirm-backdrop"
      onpointerdown={(e) => {
        confirmBackdropDown = e.target === e.currentTarget;
      }}
      onclick={(e) => {
        const shouldClose = confirmBackdropDown && e.target === e.currentTarget;
        confirmBackdropDown = false;
        if (shouldClose) closeConfirmDialog();
      }}
    >
      <div
        class="git-confirm-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="git-confirm-title"
        aria-describedby="git-confirm-copy"
      >
        <div class="git-confirm-head">
          <h2 id="git-confirm-title" class="git-confirm-title" class:danger={dlg.tone === 'danger'}>
            {dlg.title}
          </h2>
        </div>

        <p id="git-confirm-copy" class="git-confirm-copy">{dlg.message}</p>

        {#if dlg.detailPath}
          {@const parts = splitDisplayPath(dlg.detailPath)}
          <div class="git-confirm-path" title={dlg.detailPath}>
            {#if parts.dir}<span class="gcp-dir">{parts.dir}</span>{/if}<span class="gcp-name">{parts.name}</span>
          </div>
        {/if}

        <div class="git-confirm-actions">
          <button
            bind:this={confirmCancelBtn}
            type="button"
            class="git-confirm-btn"
            disabled={confirmBusy}
            onclick={closeConfirmDialog}
          >
            CANCEL
          </button>
          <button
            type="button"
            class="git-confirm-btn"
            class:danger={dlg.tone === 'danger'}
            class:primary={dlg.tone === 'primary'}
            disabled={confirmBusy}
            onclick={() => void runConfirmDialog()}
          >
            {confirmBusy ? dlg.busyLabel : dlg.confirmLabel}
          </button>
        </div>
      </div>
    </div>
  {/if}
</section>

<svelte:window
  onkeydown={(e) => {
    if (e.key === 'Escape' && confirmDialog && !confirmBusy) {
      e.preventDefault();
      closeConfirmDialog();
    }
  }}
/>

<style>
  .git-page {
    flex: 1 1 auto;
    min-height: 0;
    display: flex;
    flex-direction: column;
    background: var(--bg);
    color: #e4e4e7;
    overflow: hidden;
  }

  .git-header {
    flex: 0 0 auto;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 12px 20px 6px;
    flex-wrap: wrap;
  }

  .header-left {
    display: flex;
    align-items: center;
    gap: 10px;
    min-width: 0;
    flex-wrap: wrap;
  }

  .head-sep {
    color: #3a3a42;
    font-size: 12px;
    user-select: none;
  }

  .gh-pill {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 3px 4px;
    border-radius: 5px;
    border: none;
    background: transparent;
    color: #52525b;
    font-size: 11px;
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    cursor: pointer;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.95),
      0 0.75px 0 rgba(255, 255, 255, 0.12);
    transition: color 140ms ease, text-shadow 140ms ease;
  }

  .gh-pill svg {
    width: 12px;
    height: 12px;
    color: currentColor;
  }

  .gh-pill:hover {
    color: #e4e4e7;
    text-shadow:
      0 0 3px rgba(228, 228, 231, 0.32),
      0 0 7px rgba(161, 161, 170, 0.16);
  }

  .vis-tag {
    font-size: 8.5px;
    font-weight: 700;
    letter-spacing: 0.1em;
    color: #d4a359;
    text-shadow: none;
  }

  .header-actions {
    display: flex;
    align-items: center;
    gap: 4px;
  }

  .operation-status {
    color: #a1a1aa;
    font-size: 11px;
    margin-right: 4px;
  }

  .act-btn {
    padding: 4px 2px;
    border-radius: 4px;
    border: none;
    background: transparent;
    color: #52525b;
    font-size: 9.5px;
    font-weight: 700;
    letter-spacing: 0.13em;
    cursor: pointer;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.95),
      0 0.75px 0 rgba(255, 255, 255, 0.12);
    transition: color 140ms ease, text-shadow 140ms ease;
  }

  .act-btn:hover:not(:disabled) {
    color: #e4e4e7;
    text-shadow:
      0 0 3px rgba(228, 228, 231, 0.36),
      0 0 7px rgba(161, 161, 170, 0.18);
  }

  .act-btn.primary {
    color: #a1a1aa;
  }

  .act-btn.primary:hover:not(:disabled) {
    color: #f4f4f5;
    text-shadow:
      0 0 3px rgba(244, 244, 245, 0.42),
      0 0 8px rgba(161, 161, 170, 0.22);
  }

  .act-btn.lg {
    padding: 6px 4px;
    font-size: 10px;
  }

  .act-btn:disabled {
    opacity: 0.32;
    cursor: default;
  }

  .toast-bar {
    flex: 0 0 auto;
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 6px 20px;
    font-size: 11.5px;
  }

  .toast-bar.ok {
    background: rgba(74, 222, 128, 0.08);
    color: #86efac;
  }

  .toast-bar.err {
    background: rgba(248, 113, 113, 0.1);
    color: #fca5a5;
  }

  .toast-close {
    border: none;
    background: transparent;
    color: inherit;
    font-size: 14px;
    opacity: 0.7;
    cursor: pointer;
  }

  .toast-close:hover {
    opacity: 1;
  }

  .remote-strip {
    flex: 0 0 auto;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    margin: 4px 20px 2px;
    padding: 8px 14px;
    border-radius: 9px;
    background: #141417;
    border: 1px solid #09090b;
    font-size: 11.5px;
    color: #71717a;
    box-shadow: inset 0 1px 2px rgba(0, 0, 0, 0.35), 0 1px 0 rgba(255, 255, 255, 0.04);
  }

  .remote-strip-left {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .remote-strip-actions {
    display: flex;
    align-items: center;
    gap: 14px;
    flex-shrink: 0;
  }

  .inline-panel {
    flex: 0 0 auto;
    display: flex;
    align-items: center;
    gap: 10px;
    margin: 4px 20px 2px;
    padding: 8px 12px;
    border-radius: 9px;
    background: #141417;
    border: 1px solid #09090b;
  }

  .repo-tabs {
    flex: 0 0 auto;
    display: flex;
    align-items: center;
    gap: 18px;
    padding: 6px 20px 10px;
    overflow-x: auto;
  }

  .rtab {
    padding: 4px 0;
    border: none;
    background: transparent;
    color: #46464f;
    font-size: 9.5px;
    font-weight: 700;
    letter-spacing: 0.14em;
    cursor: pointer;
    white-space: nowrap;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.95),
      0 0.75px 0 rgba(255, 255, 255, 0.14);
    transition: color 140ms ease, text-shadow 140ms ease;
  }

  .rtab:hover {
    color: #a1a1aa;
  }

  .rtab.active {
    color: #f4f4f5;
    text-shadow:
      0 0 3px rgba(244, 244, 245, 0.38),
      0 0 8px rgba(161, 161, 170, 0.2);
  }

  .git-body {
    flex: 1 1 auto;
    min-height: 0;
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }

  .split-layout {
    flex: 1 1 auto;
    min-height: 0;
    display: flex;
    gap: 0;
    padding: 2px 20px 18px;
    overflow: hidden;
  }

  .split-layout.resizing {
    user-select: none;
    cursor: col-resize;
  }

  .split-resizer {
    flex: 0 0 16px;
    width: 16px;
    position: relative;
    cursor: col-resize;
    touch-action: none;
    outline: none;
  }

  .split-resizer::after {
    content: '';
    position: absolute;
    left: 50%;
    top: 14px;
    bottom: 14px;
    width: 2px;
    transform: translateX(-50%);
    border-radius: 2px;
    background: rgba(255, 255, 255, 0.04);
    transition: background 140ms ease, box-shadow 140ms ease;
  }

  .split-resizer:hover::after,
  .split-resizer:focus-visible::after,
  .split-resizer.active::after {
    background: rgba(228, 228, 231, 0.32);
    box-shadow: 0 0 6px rgba(228, 228, 231, 0.16);
  }

  .side-rail {
    width: 272px;
    flex: 0 0 272px;
    min-width: 180px;
    border: 1px solid #09090b;
    border-radius: 12px;
    background: #141417;
    box-shadow:
      inset 0 1px 2px rgba(0, 0, 0, 0.42),
      0 1px 0 rgba(255, 255, 255, 0.04);
    overflow-y: auto;
    display: flex;
    flex-direction: column;
    padding: 6px 0;
  }

  .side-rail.wide {
    width: 332px;
    flex: 0 0 332px;
    min-width: 220px;
  }

  .rail-section {
    padding: 8px 12px;
    display: flex;
    flex-direction: column;
    gap: 5px;
  }

  .rail-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 2px 2px 3px;
    font-size: 9px;
    font-weight: 700;
    letter-spacing: 0.15em;
    color: #46464f;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.95),
      0 0.75px 0 rgba(255, 255, 255, 0.14);
  }

  .rail-empty {
    font-size: 11px;
    color: #3f3f46;
    padding: 2px 3px;
  }

  .file-tree {
    display: flex;
    flex-direction: column;
    gap: 1px;
  }

  .folder-row {
    display: flex;
    align-items: center;
    gap: 2px;
    border-radius: 6px;
    padding: 1px 4px;
    transition: background 120ms ease;
  }

  .folder-row:hover {
    background: rgba(255, 255, 255, 0.03);
  }

  .folder-pick {
    flex: 1 1 auto;
    min-width: 0;
    border: none;
    background: transparent;
    color: #71717a;
    display: flex;
    align-items: center;
    gap: 5px;
    padding: 4px 2px;
    cursor: pointer;
    text-align: left;
    transition: color 120ms ease;
  }

  .folder-row:hover .folder-pick {
    color: #d4d4d8;
  }

  .folder-chev {
    width: 10px;
    height: 10px;
    flex: 0 0 auto;
    color: #52525b;
    transition: transform 140ms ease, color 120ms ease;
  }

  .folder-chev.open {
    transform: rotate(90deg);
  }

  .folder-ico {
    width: 12px;
    height: 12px;
    flex: 0 0 auto;
    color: #52525b;
    transition: color 120ms ease;
  }

  .folder-row:hover .folder-chev,
  .folder-row:hover .folder-ico {
    color: #a1a1aa;
  }

  .folder-name {
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 11px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .file-row {
    display: flex;
    align-items: center;
    gap: 2px;
    border-radius: 6px;
    padding: 1px 4px;
    transition: background 120ms ease;
  }

  .file-row:hover {
    background: rgba(255, 255, 255, 0.035);
  }

  .file-row.selected {
    background: rgba(255, 255, 255, 0.065);
  }

  .file-pick {
    flex: 1 1 auto;
    min-width: 0;
    border: none;
    background: transparent;
    color: #a1a1aa;
    display: flex;
    align-items: center;
    gap: 7px;
    padding: 4px 2px;
    cursor: pointer;
    text-align: left;
    transition: color 120ms ease;
  }

  .file-row:hover .file-pick,
  .file-row.selected .file-pick {
    color: #e4e4e7;
  }

  .st-tag {
    width: 11px;
    font-size: 9.5px;
    font-weight: 700;
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    text-align: center;
    flex: 0 0 auto;
  }

  .f-path {
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 11px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .row-ico {
    width: 19px;
    height: 19px;
    border: none;
    border-radius: 4px;
    background: transparent;
    color: #52525b;
    cursor: pointer;
    font-size: 13px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex: 0 0 auto;
    opacity: 0;
    transition: opacity 120ms ease, color 120ms ease;
  }

  .folder-row:hover .row-ico,
  .folder-row:focus-within .row-ico,
  .file-row:hover .row-ico,
  .file-row:focus-within .row-ico,
  .file-row.selected .row-ico {
    opacity: 1;
  }

  .row-ico:hover {
    color: #f4f4f5;
  }

  .row-ico.danger:hover {
    color: #f87171;
  }

  .commit-box {
    gap: 7px;
    padding-top: 8px;
    padding-bottom: 10px;
  }

  .commit-btns {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 2px 2px 0;
  }

  .stash-section {
    padding-top: 10px;
  }

  .rail-toggle {
    display: flex;
    align-items: center;
    gap: 5px;
    width: 100%;
    padding: 3px 2px;
    border: none;
    background: transparent;
    color: #46464f;
    font-size: 9px;
    font-weight: 700;
    letter-spacing: 0.15em;
    cursor: pointer;
    text-align: left;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.95),
      0 0.75px 0 rgba(255, 255, 255, 0.14);
    transition: color 140ms ease, text-shadow 140ms ease;
  }

  .rail-toggle:hover,
  .rail-toggle.open {
    color: #a1a1aa;
  }

  .rail-toggle:hover {
    color: #e4e4e7;
    text-shadow:
      0 0 3px rgba(228, 228, 231, 0.3),
      0 0 7px rgba(161, 161, 170, 0.14);
  }

  .rail-chev {
    width: 10px;
    height: 10px;
    flex: 0 0 auto;
    color: currentColor;
    transition: transform 140ms ease;
  }

  .rail-chev.open {
    transform: rotate(90deg);
  }

  .stash-create {
    display: flex;
    align-items: center;
    gap: 8px;
    padding-top: 2px;
  }

  .stash-list {
    display: flex;
    flex-direction: column;
    gap: 2px;
    padding-top: 2px;
  }

  .stash-row {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 5px 6px;
    border-radius: 6px;
    transition: background 120ms ease;
  }

  .stash-row:hover {
    background: rgba(255, 255, 255, 0.035);
  }

  .stash-info {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .stash-msg {
    font-size: 11px;
    color: #c8c8d0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    transition: color 120ms ease;
  }

  .stash-row:hover .stash-msg {
    color: #f4f4f5;
  }

  .stash-meta {
    display: flex;
    align-items: center;
    gap: 5px;
    font-size: 10px;
    color: #52525b;
    min-width: 0;
  }

  .stash-branch {
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    color: #63636e;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .stash-sep {
    color: #3a3a42;
    flex: 0 0 auto;
  }

  .stash-date {
    flex: 0 0 auto;
    white-space: nowrap;
  }

  .stash-actions {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    flex: 0 0 auto;
    opacity: 0;
    transition: opacity 120ms ease;
  }

  .stash-row:hover .stash-actions,
  .stash-row:focus-within .stash-actions {
    opacity: 1;
  }

  .stash-row:hover .row-ico,
  .stash-row:focus-within .row-ico {
    opacity: 1;
  }

  .main-pane {
    flex: 1 1 auto;
    min-width: 0;
    overflow-y: auto;
    padding: 0 2px 4px 0;
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .pane-msg {
    padding: 44px 20px;
    text-align: center;
    color: #52525b;
    font-size: 12px;
  }

  .metal-input,
  .metal-textarea,
  .metal-select {
    width: 100%;
    padding: 7px 10px;
    border-radius: 7px;
    border: none;
    background: #101013;
    box-shadow: inset 0 1px 3px rgba(0, 0, 0, 0.52);
    color: #e4e4e7;
    font-size: 11.5px;
    outline: none;
    transition: background 120ms ease, box-shadow 120ms ease;
  }

  .metal-input::placeholder,
  .metal-textarea::placeholder {
    color: #46464f;
  }

  .metal-input:focus,
  .metal-textarea:focus,
  .metal-select:focus {
    background: #0d0d10;
    box-shadow: inset 0 1px 3px rgba(0, 0, 0, 0.65), 0 0 0 1px rgba(255, 255, 255, 0.08);
  }

  .metal-input.sm,
  .metal-select.sm {
    padding: 5px 8px;
    font-size: 11px;
  }

  .metal-select {
    width: auto;
    cursor: pointer;
    color: #a1a1aa;
  }

  .metal-textarea {
    resize: vertical;
    font-family: inherit;
    line-height: 1.5;
  }

  .metal-textarea.commit-msg-input {
    resize: none;
    overflow-y: hidden;
    min-height: 31px;
    max-height: 240px;
  }

  .metal-textarea.commit-msg-input::-webkit-resizer {
    display: none;
  }

  .chk-lbl {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: 11px;
    color: #71717a;
    cursor: pointer;
    user-select: none;
    padding: 0 2px;
  }

  .chk-lbl input {
    accent-color: #a1a1aa;
  }

  /* Code Browser */
  .code-view {
    flex: 1 1 auto;
    min-height: 0;
    overflow-y: auto;
    padding: 2px 20px 24px;
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .code-toolbar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    flex-wrap: wrap;
  }

  .breadcrumbs {
    display: flex;
    align-items: center;
    gap: 4px;
    flex-wrap: wrap;
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 11.5px;
  }

  .crumb {
    border: none;
    background: transparent;
    color: #71717a;
    cursor: pointer;
    padding: 2px 4px;
    border-radius: 4px;
    transition: color 120ms ease;
  }

  .crumb:hover {
    color: #f4f4f5;
  }

  .crumb.current {
    color: #e4e4e7;
    cursor: default;
  }

  .crumb-sep {
    color: #3a3a42;
  }

  .code-ref-wrap {
    display: inline-flex;
    align-items: center;
    gap: 8px;
  }

  .ref-lbl {
    font-size: 9px;
    font-weight: 700;
    letter-spacing: 0.14em;
    color: #46464f;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.95),
      0 0.75px 0 rgba(255, 255, 255, 0.14);
  }

  .branches-table-card,
  .create-card,
  .checks-card {
    background: #141417;
    border: 1px solid #09090b;
    border-radius: 11px;
    overflow: hidden;
    box-shadow:
      inset 0 1px 2px rgba(0, 0, 0, 0.4),
      0 1px 0 rgba(255, 255, 255, 0.04);
  }

  .gh-toolbar {
    flex: 0 0 auto;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 2px 20px 10px;
    flex-wrap: wrap;
  }

  .seg-toggle {
    display: inline-flex;
    align-items: center;
    gap: 12px;
  }

  .seg-btn {
    padding: 3px 0;
    border: none;
    background: transparent;
    color: #46464f;
    font-size: 9px;
    font-weight: 700;
    letter-spacing: 0.13em;
    cursor: pointer;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.95),
      0 0.75px 0 rgba(255, 255, 255, 0.14);
    transition: color 140ms ease, text-shadow 140ms ease;
  }

  .seg-btn:hover {
    color: #a1a1aa;
  }

  .seg-btn.active {
    color: #f4f4f5;
    text-shadow:
      0 0 3px rgba(244, 244, 245, 0.38),
      0 0 8px rgba(161, 161, 170, 0.2);
  }

  .compare-controls {
    display: flex;
    align-items: center;
    gap: 10px;
    flex-wrap: wrap;
  }

  .compare-body {
    flex: 1 1 auto;
    overflow-y: auto;
    padding: 2px 20px 20px;
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .commit-row {
    width: calc(100% - 12px);
    margin: 1px 6px;
    padding: 8px 10px;
    border: none;
    border-radius: 7px;
    background: transparent;
    color: #a1a1aa;
    text-align: left;
    cursor: pointer;
    display: flex;
    flex-direction: column;
    gap: 4px;
    transition: background 120ms ease, color 120ms ease;
  }

  .commit-row:hover {
    background: rgba(255, 255, 255, 0.035);
    color: #e4e4e7;
  }

  .commit-row.selected {
    background: rgba(255, 255, 255, 0.07);
    color: #f4f4f5;
  }

  .cr-top {
    display: flex;
    align-items: center;
    gap: 7px;
  }

  .cr-subj {
    flex: 1 1 auto;
    font-size: 11.5px;
    font-weight: 500;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .sha-pill {
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 10.5px;
    color: #52525b;
    flex: 0 0 auto;
  }

  .sha-pill.lg {
    font-size: 11px;
    color: #71717a;
  }

  .cr-meta {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: 10.5px;
    color: #52525b;
    flex-wrap: wrap;
  }

  .cr-meta code {
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 10px;
    color: #71717a;
  }

  .cr-refs {
    display: flex;
    gap: 8px;
    flex-wrap: wrap;
  }

  .ref-pill {
    font-size: 9.5px;
    color: #7dd3fc;
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
  }

  .load-more-btn {
    margin: 8px 12px;
    padding: 6px;
    border: none;
    background: transparent;
    color: #52525b;
    font-size: 9px;
    font-weight: 700;
    letter-spacing: 0.14em;
    cursor: pointer;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.95),
      0 0.75px 0 rgba(255, 255, 255, 0.12);
    transition: color 140ms ease, text-shadow 140ms ease;
  }

  .load-more-btn:hover {
    color: #e4e4e7;
    text-shadow:
      0 0 3px rgba(228, 228, 231, 0.34),
      0 0 7px rgba(161, 161, 170, 0.16);
  }

  .detail-head-card {
    background: #141417;
    border: 1px solid #09090b;
    border-radius: 11px;
    padding: 14px 16px;
    display: flex;
    flex-direction: column;
    gap: 8px;
    box-shadow:
      inset 0 1px 2px rgba(0, 0, 0, 0.4),
      0 1px 0 rgba(255, 255, 255, 0.04);
  }

  .dh-top {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 12px;
    flex-wrap: wrap;
  }

  .dh-title-wrap {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
  }

  .dh-top h3 {
    margin: 0;
    font-size: 14px;
    font-weight: 600;
    color: #f4f4f5;
  }

  .dh-actions {
    display: flex;
    align-items: center;
    gap: 4px;
    flex-wrap: wrap;
  }

  .commit-body {
    margin: 0;
    padding: 8px 10px;
    background: #101013;
    border-radius: 7px;
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 11px;
    color: #a1a1aa;
    white-space: pre-wrap;
  }

  .dh-stats {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 11px;
    color: #71717a;
    flex-wrap: wrap;
  }

  .dh-stats code {
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    color: #d4d4d8;
  }

  .stat-add {
    color: #4ade80;
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
  }

  .stat-del {
    color: #f87171;
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
  }

  /* Worktrees & Branches Tab */
  .wt-page,
  .actions-page {
    flex: 1 1 auto;
    overflow-y: auto;
    padding: 2px 20px 28px;
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .card-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 11px 14px 6px;
    font-size: 9px;
    font-weight: 700;
    letter-spacing: 0.15em;
    color: #46464f;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.95),
      0 0.75px 0 rgba(255, 255, 255, 0.14);
  }

  .card-sub {
    font-weight: 500;
    letter-spacing: 0.04em;
    color: #52525b;
    text-shadow: none;
  }

  .tag {
    font-size: 8.5px;
    font-weight: 700;
    letter-spacing: 0.12em;
  }

  .tag.muted {
    color: #52525b;
  }

  .tag.wt {
    color: #7dd3fc;
  }

  .tag.ok {
    color: #4ade80;
  }

  .tag.warn {
    color: #fbbf24;
  }

  .br-rows {
    display: flex;
    flex-direction: column;
    padding-bottom: 6px;
  }

  .br-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 7px 14px;
    flex-wrap: wrap;
    transition: background 120ms ease;
  }

  .br-row:hover {
    background: rgba(255, 255, 255, 0.025);
  }

  .br-left,
  .br-right {
    display: flex;
    align-items: center;
    gap: 10px;
    min-width: 0;
    flex-wrap: wrap;
  }

  .br-name {
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 11.5px;
    color: #d4d4d8;
  }

  .br-name.current {
    color: #f4f4f5;
    font-weight: 600;
    text-shadow:
      0 0 3px rgba(244, 244, 245, 0.3),
      0 0 7px rgba(161, 161, 170, 0.14);
  }

  .br-subj,
  .br-date {
    font-size: 11px;
    color: #52525b;
  }

  /* GitHub PRs & Issues */
  .gh-gate,
  .center-empty {
    flex: 1 1 auto;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    padding: 36px 24px;
    text-align: center;
    color: #71717a;
  }

  .empty-card {
    max-width: 460px;
    background: #141417;
    border: 1px solid #09090b;
    border-radius: 12px;
    padding: 26px 28px;
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 10px;
    box-shadow:
      inset 0 1px 2px rgba(0, 0, 0, 0.4),
      0 1px 0 rgba(255, 255, 255, 0.04);
  }

  .empty-kicker {
    font-size: 9px;
    font-weight: 700;
    letter-spacing: 0.16em;
    color: #46464f;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.95),
      0 0.75px 0 rgba(255, 255, 255, 0.14);
  }

  .gh-gate h3,
  .empty-card h3 {
    margin: 0;
    color: #e4e4e7;
    font-size: 15px;
    font-weight: 600;
  }

  .gh-gate p,
  .empty-card p {
    margin: 4px 0 10px;
    font-size: 12px;
    line-height: 1.6;
    max-width: 440px;
  }

  .gh-gate code,
  .empty-card code {
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    color: #d4d4d8;
  }

  .create-card {
    margin: 0 20px 12px;
    flex: 0 0 auto;
  }

  .create-card .form-row,
  .create-card textarea,
  .create-card > .metal-input {
    margin: 8px 14px 0;
    width: calc(100% - 28px);
  }

  .create-card .form-row {
    display: flex;
    gap: 8px;
  }

  .create-card .form-row.two > * {
    flex: 1 1 0;
  }

  .form-foot {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: 14px;
    padding: 10px 14px 12px;
  }

  .st-pill {
    font-size: 9px;
    font-weight: 700;
    letter-spacing: 0.1em;
    flex: 0 0 auto;
  }

  .st-pill.iss-open {
    color: #4ade80;
  }

  .st-pill.iss-closed {
    color: #c084fc;
  }

  .mini-ck {
    font-size: 9.5px;
    font-weight: 700;
    letter-spacing: 0.06em;
  }

  .merge-bar {
    display: flex;
    align-items: center;
    gap: 12px;
    padding-top: 6px;
    flex-wrap: wrap;
  }

  .subtabs {
    display: flex;
    gap: 16px;
    padding-top: 4px;
  }

  .stab {
    border: none;
    background: transparent;
    color: #46464f;
    font-size: 9px;
    font-weight: 700;
    letter-spacing: 0.13em;
    padding: 3px 0;
    cursor: pointer;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.95),
      0 0.75px 0 rgba(255, 255, 255, 0.14);
    transition: color 140ms ease, text-shadow 140ms ease;
  }

  .stab:hover {
    color: #a1a1aa;
  }

  .stab.active {
    color: #f4f4f5;
    text-shadow:
      0 0 3px rgba(244, 244, 245, 0.38),
      0 0 8px rgba(161, 161, 170, 0.2);
  }

  .checks-list {
    padding: 4px 14px 10px;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .check-row {
    display: flex;
    align-items: center;
    gap: 10px;
    font-size: 11.5px;
    color: #d4d4d8;
  }

  .check-name {
    flex: 1 1 auto;
  }

  .md-card {
    background: #141417;
    border: 1px solid #09090b;
    border-radius: 11px;
    padding: 12px 16px;
    box-shadow:
      inset 0 1px 2px rgba(0, 0, 0, 0.4),
      0 1px 0 rgba(255, 255, 255, 0.04);
  }

  .md-author {
    font-size: 10.5px;
    color: #52525b;
    margin-bottom: 8px;
  }

  .md-body {
    font-size: 12.5px;
    line-height: 1.62;
    color: #d4d4d8;
  }

  .md-body :global(pre) {
    background: #101013;
    padding: 10px 12px;
    border-radius: 7px;
    overflow-x: auto;
  }

  .md-body :global(code) {
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 11.5px;
  }

  .comment-form {
    background: #141417;
    border: 1px solid #09090b;
    border-radius: 11px;
    padding: 12px 14px 4px;
    box-shadow:
      inset 0 1px 2px rgba(0, 0, 0, 0.4),
      0 1px 0 rgba(255, 255, 255, 0.04);
  }

  /* Custom confirmation modal */
  .git-confirm-backdrop {
    position: fixed;
    inset: 0;
    z-index: 60;
    background: rgba(6, 6, 9, 0.72);
    backdrop-filter: blur(4px);
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 20px;
    animation: git-confirm-fade 120ms ease;
  }

  .git-confirm-modal {
    width: min(420px, 100%);
    border-radius: 13px;
    background: #18181b;
    border: 1px solid #27272a;
    box-shadow:
      0 24px 58px rgba(0, 0, 0, 0.78),
      inset 0 1px 0 rgba(255, 255, 255, 0.05);
    padding: 18px 20px 16px;
    display: flex;
    flex-direction: column;
    gap: 12px;
    animation: git-confirm-pop 140ms cubic-bezier(0.2, 0.9, 0.25, 1);
  }

  .git-confirm-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
  }

  .git-confirm-title {
    margin: 0;
    font-size: 10px;
    font-weight: 700;
    letter-spacing: 0.16em;
    color: #e4e4e7;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.95),
      0 0.75px 0 rgba(255, 255, 255, 0.14);
  }

  .git-confirm-title.danger {
    color: #fca5a5;
    text-shadow: 0 0 8px rgba(248, 113, 113, 0.22);
  }

  .git-confirm-copy {
    margin: 0;
    font-size: 12.5px;
    line-height: 1.55;
    color: #a1a1aa;
  }

  .git-confirm-path {
    padding: 9px 11px;
    border-radius: 8px;
    background: #101013;
    border: 1px solid #09090b;
    box-shadow: inset 0 1px 3px rgba(0, 0, 0, 0.55);
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 11.5px;
    line-height: 1.45;
    overflow-wrap: anywhere;
  }

  .gcp-dir {
    color: #71717a;
  }

  .gcp-name {
    color: #f4f4f5;
    font-weight: 500;
  }

  .git-confirm-actions {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: 10px;
    padding-top: 4px;
  }

  .git-confirm-btn {
    padding: 7px 13px;
    border-radius: 7px;
    border: 1px solid #27272a;
    background: #141417;
    color: #a1a1aa;
    font-size: 9.5px;
    font-weight: 700;
    letter-spacing: 0.14em;
    cursor: pointer;
    box-shadow:
      inset 0 1px 0 rgba(255, 255, 255, 0.04),
      0 1px 2px rgba(0, 0, 0, 0.4);
    transition: color 140ms ease, border-color 140ms ease, background 140ms ease, box-shadow 140ms ease;
  }

  .git-confirm-btn:hover:not(:disabled) {
    color: #f4f4f5;
    border-color: #3f3f46;
    background: #1c1c21;
  }

  .git-confirm-btn:focus-visible {
    outline: none;
    box-shadow: 0 0 0 1.5px rgba(228, 228, 231, 0.35);
  }

  .git-confirm-btn.danger {
    color: #fca5a5;
    border-color: rgba(248, 113, 113, 0.3);
    background: rgba(248, 113, 113, 0.09);
  }

  .git-confirm-btn.danger:hover:not(:disabled) {
    color: #fecaca;
    border-color: rgba(248, 113, 113, 0.55);
    background: rgba(248, 113, 113, 0.16);
    box-shadow: 0 0 12px rgba(248, 113, 113, 0.18);
  }

  .git-confirm-btn.primary {
    color: #f4f4f5;
    border-color: #3f3f46;
    background: #232329;
  }

  .git-confirm-btn.primary:hover:not(:disabled) {
    border-color: #52525b;
    background: #2c2c34;
    box-shadow: 0 0 10px rgba(228, 228, 231, 0.1);
  }

  .git-confirm-btn:disabled {
    opacity: 0.45;
    cursor: default;
  }

  @keyframes git-confirm-fade {
    from {
      opacity: 0;
    }
    to {
      opacity: 1;
    }
  }

  @keyframes git-confirm-pop {
    from {
      opacity: 0;
      transform: translateY(4px) scale(0.98);
    }
    to {
      opacity: 1;
      transform: translateY(0) scale(1);
    }
  }

  .file-c-badge {
    margin-left: auto;
    flex: 0 0 auto;
    min-width: 16px;
    height: 15px;
    padding: 0 4px;
    border-radius: 999px;
    background: rgba(250, 204, 21, 0.14);
    color: #fde047;
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 9.5px;
    font-weight: 700;
    font-variant-numeric: tabular-nums;
    display: inline-flex;
    align-items: center;
    justify-content: center;
  }

  .comments-section {
    padding-top: 10px;
  }

  .rail-toggle-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 4px;
  }

  .rail-count-pill {
    margin-left: 2px;
    min-width: 16px;
    height: 15px;
    padding: 0 5px;
    border-radius: 999px;
    background: rgba(250, 204, 21, 0.15);
    color: #fde047;
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 9.5px;
    font-weight: 700;
    letter-spacing: 0;
    text-shadow: none;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    font-variant-numeric: tabular-nums;
  }

  .comments-rail-controls {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    flex: 0 0 auto;
  }

  .rail-mini-toggle {
    border: none;
    background: transparent;
    color: #52525b;
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 9.5px;
    font-weight: 600;
    letter-spacing: 0.06em;
    padding: 2px 5px;
    border-radius: 4px;
    cursor: pointer;
    transition: color 120ms ease, background-color 120ms ease;
  }

  .rail-mini-toggle:hover,
  .rail-mini-toggle.active {
    color: #d4d4d8;
    background: rgba(255, 255, 255, 0.06);
  }

  .comments-rail-list {
    display: flex;
    flex-direction: column;
    gap: 3px;
    padding-top: 2px;
  }

  .comment-rail-row {
    display: flex;
    align-items: flex-start;
    gap: 4px;
    padding: 5px 5px 5px 6px;
    border-radius: 6px;
    background: rgba(255, 255, 255, 0.015);
    transition: background 120ms ease;
  }

  .comment-rail-row:hover {
    background: rgba(255, 255, 255, 0.045);
  }

  .comment-rail-row.resolved {
    opacity: 0.72;
  }

  .comment-rail-pick {
    flex: 1 1 auto;
    min-width: 0;
    border: none;
    background: transparent;
    padding: 0;
    text-align: left;
    cursor: pointer;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .comment-rail-top {
    display: flex;
    align-items: center;
    gap: 5px;
    min-width: 0;
  }

  .rail-c-dot {
    width: 5px;
    height: 5px;
    border-radius: 50%;
    flex: 0 0 auto;
    background: #facc15;
    box-shadow: 0 0 5px rgba(250, 204, 21, 0.45);
  }

  .rail-c-dot.resolved {
    background: #4ade80;
    box-shadow: none;
  }

  .comment-rail-file {
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 10.5px;
    color: #d4d4d8;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .comment-rail-anchor {
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 9.5px;
    color: #71717a;
    flex: 0 0 auto;
    font-variant-numeric: tabular-nums;
  }

  .comment-rail-body {
    font-size: 11px;
    color: #a1a1aa;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .comment-rail-res {
    font-size: 10px;
    color: #4ade80;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .comment-rail-acts {
    display: inline-flex;
    align-items: center;
    gap: 1px;
    flex: 0 0 auto;
    opacity: 0;
    transition: opacity 120ms ease;
  }

  .comment-rail-row:hover .comment-rail-acts,
  .comment-rail-row:focus-within .comment-rail-acts {
    opacity: 1;
  }

  .comment-rail-row:hover .row-ico,
  .comment-rail-row:focus-within .row-ico {
    opacity: 1;
  }

  .stab-local-badge {
    margin-left: 5px;
    padding: 0 5px;
    border-radius: 999px;
    background: rgba(250, 204, 21, 0.16);
    color: #fde047;
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 9.5px;
    font-weight: 700;
    font-variant-numeric: tabular-nums;
  }

  /* Sleek dark scrollbars */
  .side-rail::-webkit-scrollbar,
  .main-pane::-webkit-scrollbar,
  .code-view::-webkit-scrollbar,
  .compare-body::-webkit-scrollbar,
  .wt-page::-webkit-scrollbar,
  .actions-page::-webkit-scrollbar,
  .code-lines-wrap::-webkit-scrollbar,
  .repo-tabs::-webkit-scrollbar {
    width: 5px;
    height: 5px;
  }

  .side-rail::-webkit-scrollbar-track,
  .main-pane::-webkit-scrollbar-track,
  .code-view::-webkit-scrollbar-track,
  .compare-body::-webkit-scrollbar-track,
  .wt-page::-webkit-scrollbar-track,
  .actions-page::-webkit-scrollbar-track,
  .code-lines-wrap::-webkit-scrollbar-track,
  .repo-tabs::-webkit-scrollbar-track {
    background: transparent;
  }

  .side-rail::-webkit-scrollbar-thumb,
  .main-pane::-webkit-scrollbar-thumb,
  .code-view::-webkit-scrollbar-thumb,
  .compare-body::-webkit-scrollbar-thumb,
  .wt-page::-webkit-scrollbar-thumb,
  .actions-page::-webkit-scrollbar-thumb,
  .code-lines-wrap::-webkit-scrollbar-thumb,
  .repo-tabs::-webkit-scrollbar-thumb {
    background: #27272a;
    border-radius: 3px;
  }

  .side-rail::-webkit-scrollbar-thumb:hover,
  .main-pane::-webkit-scrollbar-thumb:hover,
  .code-view::-webkit-scrollbar-thumb:hover,
  .compare-body::-webkit-scrollbar-thumb:hover,
  .wt-page::-webkit-scrollbar-thumb:hover,
  .actions-page::-webkit-scrollbar-thumb:hover,
  .code-lines-wrap::-webkit-scrollbar-thumb:hover,
  .repo-tabs::-webkit-scrollbar-thumb:hover {
    background: #3f3f46;
  }
</style>

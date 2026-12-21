<script lang="ts">
  import { onMount, untrack } from 'svelte';
  import { Dialogs, Events } from '@wailsio/runtime';
  import { ListProviders, ResolveApproval, RevealCompletionFile } from '../bindings/steel/internal/agent/runner.js';
  import type { ProviderOption } from '../bindings/steel/internal/agent/models.js';
  import {
    GetChat,
    GetModelConfig,
    ListAllPendingApprovals,
    ListProjects,
  } from '../bindings/steel/internal/store/store.js';
  import {
    ProjectStatus,
    type ModelConfig,
    type Project,
    type Ticket,
  } from '../bindings/steel/internal/store/models.js';
  import type { AgentStreamEvent } from './agentMeta.js';
  import Titlebar, { type AppView } from './Titlebar.svelte';
  import Home from './Home.svelte';
  import ProjectsView from './ProjectsView.svelte';
  import ProjectPageView from './ProjectPageView.svelte';
  import TasksView from './TasksView.svelte';
  import GitView from './GitView.svelte';
  import CreateProjectModal from './CreateProjectModal.svelte';
  import ChatHistoryPanel from './ChatHistoryPanel.svelte';
  import NotificationPanel from './NotificationPanel.svelte';
  import NotificationToast from './NotificationToast.svelte';
  import SettingsView from './SettingsView.svelte';
  import {
    shouldNavigateHomeOnCtrlH,
    shouldNavigateProjectsOnCtrlP,
    shouldNavigateTasksOnCtrlT,
    shouldStartChatOnCtrlN,
  } from './chatSessions.js';
  import {
    applyStreamEventToNotifications,
    clearPassiveNotifications,
    dismissNotification,
    enrichChatMetaInNotifications,
    findNewNotificationIds,
    hydratePendingApprovalNotifications,
    isActionableNotification,
    markPassiveNotificationsRead,
    notificationToastDurationMs,
    removeApprovalNotification,
    removeChatNotifications,
    shouldSkipNotification,
    summarizeNotificationBadge,
    type AppNotification,
    type NotificationChatMeta,
  } from './notifications.js';

  let projects = $state<Project[]>([]);
  let loaded = $state(false);
  let providers = $state<ProviderOption[]>([]);
  let modelConfig = $state<ModelConfig>({
    defaultProviderId: '',
    defaultModelId: '',
    defaultEffort: '',
    providerDefaults: {},
    providerEfforts: {},
  });
  let modelConfigLoaded = $state(false);
  let view = $state<AppView>('home');
  let homeResetNonce = $state(0);
  let historyOpen = $state(false);
  let historyRevision = $state(0);
  let notificationsOpen = $state(false);
  let notifications = $state<AppNotification[]>([]);
  const doneApprovalChats = new Set<string>();
  let activeToastIds = $state<string[]>([]);
  const toastTimers = new Map<string, ReturnType<typeof setTimeout>>();
  const MAX_VISIBLE_TOASTS = 3;
  let busyApprovalIds = $state<Record<string, boolean>>({});
  let ticketsRevision = $state(0);
  let activeChatId = $state<string | null>(null);
  let runningChatIds = $state<string[]>([]);
  let openChatRequest = $state<{ chatId: string; nonce: number } | null>(null);
  let openTicketRequest = $state<{ ticketId: string; nonce: number } | null>(null);
  let openWorkDirRequest = $state<{ projectId: string; workDir: string; nonce: number } | null>(null);
  let deletedChatRequest = $state<{ chatId: string; nonce: number } | null>(null);
  let nextOpenChatNonce = 0;
  let nextOpenTicketNonce = 0;
  let nextOpenWorkDirNonce = 0;
  let nextDeletedChatNonce = 0;
  let selectedProjectId = $state<string | null>(null);
  let openedProjectId = $state<string | null>(null);
  let initialTaskProjectId = $state<string | null>(null);
  let pagesRevision = $state(0);
  let picking = $state(false);
  let pendingFolder = $state<string | null>(null);
  let pendingProjectStatus = $state<ProjectStatus>(ProjectStatus.ProjectStatusIndefinite);

  const openedProject = $derived(
    openedProjectId ? projects.find((p) => p.id === openedProjectId) ?? null : null,
  );
  // Home remains mounted while another tab is visible.
  const visibleChatId = $derived(view === 'home' ? activeChatId : null);
  const visibleNotifications = $derived(
    visibleChatId ? removeChatNotifications(notifications, visibleChatId) : notifications,
  );
  const notificationBadge = $derived(summarizeNotificationBadge(visibleNotifications));
  const activeToasts = $derived(
    activeToastIds
      .map((id) => visibleNotifications.find((n) => n.id === id))
      .filter((n): n is AppNotification => Boolean(n))
      .slice(0, MAX_VISIBLE_TOASTS),
  );

  const dismissToast = (id: string): void => {
    const timer = toastTimers.get(id);
    if (timer) {
      clearTimeout(timer);
      toastTimers.delete(id);
    }
    if (activeToastIds.includes(id)) {
      activeToastIds = activeToastIds.filter((item) => item !== id);
    }
  };

  // Opening a thread, including by returning to Home, consumes its existing alerts.
  $effect(() => {
    const chatId = visibleChatId;
    if (!chatId) return;
    untrack(() => {
      for (const item of notifications) {
        if (item.chatId !== chatId) continue;
        dismissToast(item.id);
        if (!isActionableNotification(item)) item.read = true;
      }
    });
  });

  const clearAllToasts = (): void => {
    for (const timer of toastTimers.values()) {
      clearTimeout(timer);
    }
    toastTimers.clear();
    if (activeToastIds.length > 0) {
      activeToastIds = [];
    }
  };

  const scheduleToastDismiss = (item: AppNotification): void => {
    const prev = toastTimers.get(item.id);
    if (prev) clearTimeout(prev);
    toastTimers.set(
      item.id,
      setTimeout(() => {
        dismissToast(item.id);
      }, notificationToastDurationMs(item.kind)),
    );
  };

  const showToastForNotification = (item: AppNotification): void => {
    if (notificationsOpen) return;
    activeToastIds = [item.id, ...activeToastIds.filter((id) => id !== item.id)].slice(
      0,
      MAX_VISIBLE_TOASTS,
    );
    scheduleToastDismiss(item);
  };

  const handleToastHoverChange = (id: string, hovering: boolean): void => {
    if (hovering) {
      const timer = toastTimers.get(id);
      if (timer) {
        clearTimeout(timer);
        toastTimers.delete(id);
      }
      return;
    }
    const item = notifications.find((n) => n.id === id);
    if (item && activeToastIds.includes(id)) {
      scheduleToastDismiss(item);
    }
  };

  const ingestNotificationEvent = (ev: AgentStreamEvent): void => {
    if (shouldSkipNotification(ev, visibleChatId, doneApprovalChats)) return;
    const prev = notifications;
    const cached = ev.chatId ? chatMetaCache.get(ev.chatId) : undefined;
    let next = applyStreamEventToNotifications(prev, ev, cached ?? {});
    if (notificationsOpen) {
      next = markPassiveNotificationsRead(next);
    }
    notifications = next;

    // Pop a floating top banner box for every newly created notification.
    const addedIds = findNewNotificationIds(prev, next);
    for (const addedId of addedIds) {
      const created = next.find((n) => n.id === addedId);
      if (created) {
        showToastForNotification(created);
      }
    }

    // Clear toast immediately if a resolved event removed its underlying notification.
    if (activeToastIds.length > 0) {
      const nextIds = new Set(next.map((n) => n.id));
      for (const toastId of [...activeToastIds]) {
        if (!nextIds.has(toastId)) {
          dismissToast(toastId);
        }
      }
    }

    if (
      ev.chatId &&
      ev.kind !== 'question_resolved' &&
      ev.kind !== 'approval_resolved' &&
      (!cached?.chatTitle || !cached?.projectName)
    ) {
      fetchChatMeta(ev.chatId, true);
    }
  };

  const chatMetaCache = new Map<string, NotificationChatMeta & { projectId: string }>();

  const fetchChatMeta = (chatId: string, force = false): void => {
    if (!chatId) return;
    if (!force && chatMetaCache.has(chatId)) return;
    GetChat(chatId)
      .then((detail) => {
        if (!detail?.chat) return;
        const projName = projects.find((p) => p.id === detail.chat.projectId)?.name ?? '';
        const meta = {
          projectId: detail.chat.projectId,
          chatTitle: detail.chat.title ?? '',
          projectName: projName,
        };
        chatMetaCache.set(chatId, meta);
        notifications = enrichChatMetaInNotifications(
          notifications,
          chatId,
          meta.chatTitle ?? '',
          meta.projectName ?? '',
        );
      })
      .catch(() => {});
  };

  onMount(() => {
    ListProjects()
      .then((list) => {
        projects = list ?? [];
        if (projects.length > 0) {
          selectedProjectId = projects[0].id;
        }
      })
      .catch(console.error)
      .finally(() => {
        loaded = true;
      });

    ListProviders()
      .then((list) => {
        providers = list ?? [];
      })
      .catch(console.error);

    GetModelConfig()
      .then((cfg) => {
        if (cfg) {
          modelConfig = {
            ...cfg,
            defaultProviderId: cfg.defaultProviderId ?? '',
            defaultModelId: cfg.defaultModelId ?? '',
            defaultEffort: cfg.defaultEffort ?? '',
            providerDefaults: cfg.providerDefaults ?? {},
            providerEfforts: cfg.providerEfforts ?? {},
          };
        }
      })
      .catch(console.error)
      .finally(() => {
        modelConfigLoaded = true;
      });

    ListAllPendingApprovals()
      .then((pending) => {
        if (!pending || pending.length === 0) return;
        for (const item of pending) {
          if (item.chatId && (item.chatTitle || item.projectName)) {
            chatMetaCache.set(item.chatId, {
              projectId: item.projectId,
              chatTitle: item.chatTitle,
              projectName: item.projectName,
            });
          }
        }
        notifications = hydratePendingApprovalNotifications(notifications, pending);
      })
      .catch(console.error);

    const offStream = Events.On('agent:stream', (event) => {
      const payload = event.data as AgentStreamEvent | AgentStreamEvent[];
      const ev = Array.isArray(payload) ? payload[0] : payload;
      if (!ev) return;

      if (ev.kind === 'tickets_changed') {
        ticketsRevision += 1;
        return;
      }
      if (ev.kind === 'chat_renamed' && ev.chatId) {
        fetchChatMeta(ev.chatId, true);
        return;
      }

      if (
        ev.kind === 'question_request' ||
        ev.kind === 'question_resolved' ||
        ev.kind === 'approval_request' ||
        ev.kind === 'approval_resolved' ||
        ev.kind === 'error'
      ) {
        ingestNotificationEvent(ev);
      }
    });

    const handleGlobalKeydown = (e: KeyboardEvent): void => {
      if (!e.ctrlKey && !e.metaKey) return;
      const navCtx = {
        modalOpen: pendingFolder !== null || document.querySelector('dialog[open], [aria-modal="true"]') !== null,
        ctrlKey: e.ctrlKey,
        metaKey: e.metaKey,
        altKey: e.altKey,
        shiftKey: e.shiftKey,
        key: e.key,
        repeat: e.repeat,
      };
      if (shouldStartChatOnCtrlN(navCtx, view)) {
        e.preventDefault();
        e.stopPropagation();
        if (selectedProjectId) handleNewChatInProject(selectedProjectId);
        else handleNavigate('home');
      } else if (shouldNavigateHomeOnCtrlH(navCtx)) {
        e.preventDefault();
        e.stopPropagation();
        handleNavigate('home');
      } else if (shouldNavigateTasksOnCtrlT(navCtx)) {
        e.preventDefault();
        e.stopPropagation();
        handleNavigate('tasks');
      } else if (shouldNavigateProjectsOnCtrlP(navCtx)) {
        e.preventDefault();
        e.stopPropagation();
        handleNavigate('projects');
      }
    };
    window.addEventListener('keydown', handleGlobalKeydown, true);
    return () => {
      offStream();
      clearAllToasts();
      window.removeEventListener('keydown', handleGlobalKeydown, true);
    };
  });

  const pickProjectDir = async (
    initialStatus: ProjectStatus = ProjectStatus.ProjectStatusIndefinite,
  ): Promise<void> => {
    if (picking) return;
    picking = true;
    try {
      const selected = await Dialogs.OpenFile({
        Title: 'Select a project directory',
        CanChooseDirectories: true,
        CanChooseFiles: false,
      });
      if (typeof selected === 'string' && selected.trim() !== '') {
        pendingProjectStatus = initialStatus;
        pendingFolder = selected;
      }
    } catch (err) {
      console.error(err);
    } finally {
      picking = false;
    }
  };

  const refreshProjects = async (): Promise<void> => {
    try {
      const list = (await ListProjects()) ?? [];
      projects = list;
      if (!selectedProjectId && list.length > 0) {
        selectedProjectId = list[0].id;
      } else if (selectedProjectId && !list.some((p) => p.id === selectedProjectId)) {
        selectedProjectId = list[0]?.id ?? null;
      }
    } catch (err) {
      console.error(err);
    }
  };

  const handleProjectCreated = (project: Project): void => {
    projects = [project, ...projects];
    selectedProjectId = project.id;
    pendingFolder = null;
    historyRevision += 1;
  };

  const handleSelectProject = (project: Project): void => {
    selectedProjectId = project.id;
    // Bubble selected project to the front so it becomes the most recently worked-on default.
    projects = [project, ...projects.filter((p) => p.id !== project.id)];
  };

  const handleProjectUpdated = (updated: Project): void => {
    const renamed = projects.some((p) => p.id === updated.id && p.name !== updated.name);
    projects = projects.map((p) => (p.id === updated.id ? updated : p));
    if (!renamed) return;
    historyRevision += 1;
    for (const meta of chatMetaCache.values()) {
      if (meta.projectId === updated.id) meta.projectName = updated.name;
    }
    for (const notice of notifications) {
      if (chatMetaCache.get(notice.chatId)?.projectId === updated.id) notice.projectName = updated.name;
    }
  };

  const handleProjectDeleted = (projectId: string): void => {
    const remaining = projects.filter((p) => p.id !== projectId);
    projects = remaining;
    if (openedProjectId === projectId) {
      openedProjectId = null;
    }
    if (selectedProjectId === projectId) {
      selectedProjectId = remaining[0]?.id ?? null;
    }
    historyRevision += 1;
  };

  const handleOpenProjectPage = (project: Project): void => {
    selectedProjectId = project.id;
    openedProjectId = project.id;
    view = 'projects';
  };

  const handleNavigate = (next: AppView, taskProjectId: string | null = null): void => {
    initialTaskProjectId = taskProjectId;
    historyOpen = false;
    notificationsOpen = false;
    if (next === 'home' && view === 'home') {
      homeResetNonce += 1;
    }
    // Resume the Projects tab on return; reselect it to go back to the board.
    if (next === 'projects' && view === 'projects') {
      openedProjectId = null;
    }
    openChatRequest = null;
    view = next;
  };

  const handleToggleHistory = (): void => {
    notificationsOpen = false;
    historyOpen = !historyOpen;
  };

  const handleToggleNotifications = (): void => {
    historyOpen = false;
    const nextOpen = !notificationsOpen;
    notificationsOpen = nextOpen;
    if (nextOpen) {
      clearAllToasts();
      notifications = markPassiveNotificationsRead(notifications);
    }
  };

  const handleSelectHistoryChat = (chatId: string): void => {
    historyOpen = false;
    notificationsOpen = false;
    for (const item of activeToasts) {
      if (item.chatId === chatId) {
        dismissToast(item.id);
      }
    }
    view = 'home';
    openChatRequest = { chatId, nonce: ++nextOpenChatNonce };
  };

  const handleDismissNotification = (id: string): void => {
    dismissToast(id);
    notifications = dismissNotification(notifications, id);
  };

  const handleSelectNotification = (item: AppNotification): void => {
    if (item.kind === 'done') {
      handleDismissNotification(item.id);
      if (item.outputFile) {
        notificationsOpen = false;
        void RevealCompletionFile(item.chatId, item.outputFile).catch(() => handleSelectHistoryChat(item.chatId));
        return;
      }
    }
    handleSelectHistoryChat(item.chatId);
  };

  // History "+" and Ctrl+N share the same composer reset, even from another tab.
  const handleNewChatInProject = (projectId: string): void => {
    const project = projects.find((p) => p.id === projectId);
    if (!project) return;
    historyOpen = false;
    notificationsOpen = false;
    handleSelectProject(project);
    openChatRequest = null;
    homeResetNonce += 1;
    view = 'home';
  };

  const handleResolveNotificationApproval = async (
    approvalId: string,
    approved: boolean,
  ): Promise<void> => {
    if (busyApprovalIds[approvalId]) return;
    busyApprovalIds = { ...busyApprovalIds, [approvalId]: true };
    try {
      await ResolveApproval(approvalId, approved);
      dismissToast(`a:${approvalId}`);
      notifications = removeApprovalNotification(notifications, approvalId);
    } catch (err) {
      console.error(err);
    } finally {
      const next = { ...busyApprovalIds };
      delete next[approvalId];
      busyApprovalIds = next;
    }
  };

  const handleChatDeleted = (chatId: string): void => {
    if (activeChatId === chatId) {
      activeChatId = null;
      openChatRequest = null;
    }
    chatMetaCache.delete(chatId);
    doneApprovalChats.delete(chatId);
    for (const item of activeToasts) {
      if (item.chatId === chatId) {
        dismissToast(item.id);
      }
    }
    notifications = removeChatNotifications(notifications, chatId);
    deletedChatRequest = { chatId, nonce: ++nextDeletedChatNonce };
    historyRevision += 1;
  };

  const handleOpenTicketChat = (ticket: Ticket): void => {
    if (projects.some((p) => p.id === ticket.projectId)) {
      selectedProjectId = ticket.projectId;
    }
    openChatRequest = null;
    homeResetNonce += 1;
    openTicketRequest = { ticketId: ticket.id, nonce: ++nextOpenTicketNonce };
    view = 'home';
  };

  const handleStartChatInWorktree = (project: Project, workDir: string): void => {
    handleSelectProject(project);
    openChatRequest = null;
    homeResetNonce += 1;
    openWorkDirRequest = { projectId: project.id, workDir, nonce: ++nextOpenWorkDirNonce };
    view = 'home';
  };
</script>

<Titlebar
  {view}
  {historyOpen}
  {notificationsOpen}
  notificationCount={notificationBadge.count}
  notificationTone={notificationBadge.tone}
  onNavigate={handleNavigate}
  onToggleHistory={handleToggleHistory}
  onToggleNotifications={handleToggleNotifications}
/>

<ChatHistoryPanel
  open={historyOpen}
  {activeChatId}
  {runningChatIds}
  revision={historyRevision}
  onSelectChat={handleSelectHistoryChat}
  onNewChat={handleNewChatInProject}
  onChatDeleted={handleChatDeleted}
  onClose={() => (historyOpen = false)}
/>

<NotificationPanel
  open={notificationsOpen}
  items={visibleNotifications}
  {busyApprovalIds}
  onSelectNotification={handleSelectNotification}
  onResolveApproval={(id, approved) => void handleResolveNotificationApproval(id, approved)}
  onDismiss={handleDismissNotification}
  onClearPassive={() => (notifications = clearPassiveNotifications(notifications))}
  onClose={() => (notificationsOpen = false)}
/>

<NotificationToast
  items={activeToasts}
  {busyApprovalIds}
  onSelectNotification={handleSelectNotification}
  onResolveApproval={(id, approved) => void handleResolveNotificationApproval(id, approved)}
  onDismissToast={dismissToast}
  onHoverChange={handleToastHoverChange}
/>

{#if view === 'projects'}
  {#if openedProject}
    <ProjectPageView
      project={openedProject}
      {pagesRevision}
    />
  {:else}
    <ProjectsView
      {projects}
      {selectedProjectId}
      {picking}
      onOpenProject={handleOpenProjectPage}
      onOpenProjectTasks={(project) => {
        selectedProjectId = project.id;
        handleNavigate('tasks', project.id);
      }}
      onAddProject={(status) => void pickProjectDir(status)}
      onProjectUpdated={handleProjectUpdated}
      onProjectDeleted={handleProjectDeleted}
    />
  {/if}
{:else if view === 'tasks'}
  <TasksView
    {projects}
    {selectedProjectId}
    initialProjectId={initialTaskProjectId}
    {ticketsRevision}
    onAddProject={() => void pickProjectDir()}
    onOpenTicketChat={(ticket) => handleOpenTicketChat(ticket)}
  />
{:else if view === 'git'}
  <GitView
    {projects}
    {selectedProjectId}
    onSelectProject={handleSelectProject}
    onStartChatInWorktree={handleStartChatInWorktree}
    onTicketsChanged={() => (ticketsRevision += 1)}
  />
{/if}

<!-- Keep provider scans and unsaved context alive across navigation. -->
<SettingsView
  active={view === 'settings'}
  {providers}
  config={modelConfig}
  onSaved={(next) => {
    modelConfig = next;
  }}
/>

<!-- Keep Home mounted across tab switches so active chats and live streams are never lost. -->
<div class="home-slot" class:hidden={view !== 'home'}>
  <Home
    active={view === 'home'}
    {projects}
    {loaded}
    {providers}
    {modelConfig}
    {modelConfigLoaded}
    {selectedProjectId}
    {picking}
    resetNonce={homeResetNonce}
    {openChatRequest}
    {openTicketRequest}
    {openWorkDirRequest}
    {deletedChatRequest}
    onSelectProject={handleSelectProject}
    onAddProject={() => void pickProjectDir()}
    onActiveChatChange={(id) => (activeChatId = id)}
    onRunningChatsChange={(ids) => (runningChatIds = ids)}
    onHistoryChanged={() => (historyRevision += 1)}
    onProjectsChanged={() => void refreshProjects()}
    onPagesChanged={() => (pagesRevision += 1)}
    onThreadCompleted={ingestNotificationEvent}
  />
</div>

{#if pendingFolder !== null}
  <CreateProjectModal
    folder={pendingFolder}
    initialStatus={pendingProjectStatus}
    onCreated={handleProjectCreated}
    onCancel={() => (pendingFolder = null)}
  />
{/if}

<style>
  .home-slot {
    flex: 1 1 auto;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }

  .home-slot.hidden {
    display: none;
  }
</style>

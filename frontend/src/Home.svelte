<script lang="ts">
  import { onMount, tick, untrack } from 'svelte';
  import { Events } from '@wailsio/runtime';
  import {
    AnswerQuestion,
    CancelRun,
    EnsureThreadOutline,
    GetProviderUsage,
    ResolveApproval,
    StartProjectPrompt,
  } from '../bindings/steel/internal/agent/runner.js';
  import {
    EffortLevel,
    type ProviderOption,
    type ProviderUsage,
    type QuestionAnswerInput,
  } from '../bindings/steel/internal/agent/models.js';
  import {
    BranchChat,
    GetChat,
    ListChatTickets,
    ListProjectTickets,
    ReplaceChatQueuedMessages,
    RewindChatMessages,
    SetChatWorkDir,
  } from '../bindings/steel/internal/store/store.js';
  import { isImageFile, saveAttachmentFile } from './attachmentFiles.js';
  import type {
    ChatAttachment,
    ChatDetail,
    ModelConfig,
    Project,
    Ticket,
    TicketStatus,
  } from '../bindings/steel/internal/store/models.js';
  import type { AgentStreamEvent } from './agentMeta.js';
  import { approvalsFromPending, toolContinuationPrompt } from './approvals.js';
  import { resolveOverallDefault } from './modelConfig.js';
  import { STATUS_COLUMNS } from './taskMeta.js';
  import Title from './Title.svelte';
  import ProjectSelector from './ProjectSelector.svelte';
  import GitBranchSelector from './GitBranchSelector.svelte';
  import AgentSelector from './AgentSelector.svelte';
  import ProviderUsageRing from './ProviderUsageRing.svelte';
  import PromptEditor from './PromptEditor.svelte';
  import ChatFeed, { type ChatMessage, type EditModelSelection } from './ChatFeed.svelte';
  import ThreadOutlineRail from './ThreadOutlineRail.svelte';
  import ImageLightbox from './ImageLightbox.svelte';
  import MessageQueueBar from './MessageQueueBar.svelte';
  import TaskModal from './TaskModal.svelte';
  import ThreadContentSearchModal from './ThreadContentSearchModal.svelte';
  import ThreadQuickSwitcher from './ThreadQuickSwitcher.svelte';
  import {
    shouldCreateTicketOnCtrlShiftT,
    shouldOpenThreadSearchOnCtrlShiftF,
    shouldOpenThreadSwitcherOnCtrlO,
  } from './threadSearch.js';
  import { detectTabularFormatFromPath, isTabularAttachment } from './tabular.js';
  import {
    applyMessageSummary,
    buildThreadOutline,
    needsOutlineBackfill,
  } from './threadOutline.js';
  import { extractTicketIdsFromText } from './chatActions.js';
  import { restoreMessageParts } from './chatTimeline.js';
  import {
    applyEventToSession,
    dismissApprovalInSessions,
    findSessionKeyForEvent,
    isSessionStreaming,
    mergeReferencedTickets,
    runningChatIds,
    shouldCancelOnCtrlC,
    type ChatSession,
  } from './chatSessions.js';
  import {
    enqueueMessage,
    moveQueued,
    removeQueued,
    type QueuedMessage,
  } from './messageQueue.js';

  let {
    active = true,
    projects,
    loaded,
    providers,
    modelConfig,
    modelConfigLoaded = false,
    selectedProjectId,
    picking = false,
    resetNonce = 0,
    openChatRequest = null,
    openTicketRequest = null,
    openWorkDirRequest = null,
    deletedChatRequest = null,
    onSelectProject,
    onAddProject,
    onActiveChatChange,
    onRunningChatsChange,
    onHistoryChanged,
    onProjectsChanged,
    onThreadCompleted,
  }: {
    active?: boolean;
    projects: Project[];
    loaded: boolean;
    providers: ProviderOption[];
    modelConfig: ModelConfig;
    modelConfigLoaded?: boolean;
    selectedProjectId: string | null;
    picking?: boolean;
    resetNonce?: number;
    openChatRequest?: { chatId: string; nonce: number } | null;
    openTicketRequest?: { ticketId: string; nonce: number } | null;
    openWorkDirRequest?: { projectId: string; workDir: string; nonce: number } | null;
    deletedChatRequest?: { chatId: string; nonce: number } | null;
    onSelectProject: (project: Project) => void;
    onAddProject: () => void;
    onActiveChatChange?: (chatId: string | null) => void;
    onRunningChatsChange?: (chatIds: string[]) => void;
    onHistoryChanged?: () => void;
    onProjectsChanged?: () => void;
    onThreadCompleted?: (ev: AgentStreamEvent) => void;
  } = $props();

  let prompt = $state('');
  let composerFocused = $state(false);
  let pickHovered = $state(false);
  let editor: PromptEditor | undefined = $state();
  let selectedWorkDir = $state('');
  let gitRevision = $state(0);

  let providerId = $state('gemini');
  let modelId = $state('neon');
  let effort = $state<EffortLevel>(EffortLevel.EffortHigh);

  let usageByProvider = $state<Record<string, ProviderUsage>>({});
  let usageLoadingByProvider = $state<Record<string, boolean>>({});
  const usageInFlight = new Set<string>();
  const activeUsage = $derived(usageByProvider[providerId] ?? null);
  const activeUsageLoading = $derived(Boolean(usageLoadingByProvider[providerId]));

  const refreshUsage = async (targetProviderId: string, force = false): Promise<void> => {
    const id = targetProviderId.trim();
    if (!id || usageInFlight.has(id)) return;
    usageInFlight.add(id);
    usageLoadingByProvider = { ...usageLoadingByProvider, [id]: true };
    try {
      const result = await GetProviderUsage(id, force);
      if (result) {
        usageByProvider = { ...usageByProvider, [id]: result };
      }
    } catch (err) {
      console.error(err);
    } finally {
      usageInFlight.delete(id);
      usageLoadingByProvider = { ...usageLoadingByProvider, [id]: false };
    }
  };
  // Derived from the @ ticket chips inside the prompt editor; the chips are the single source of truth.
  let selectedTicketIds = $state<string[]>([]);
  let tickets = $state<Ticket[]>([]);

  // Per-chat live sessions stay alive in the background across chat switches until explicitly stopped or app exits.
  let sessions = $state<Record<string, ChatSession>>({});
  let viewedSessionKey = $state<string | null>(null);
  let scrollResetNonce = $state(0);
  let instantChatSwitch = $state(false);

  const currentSession = $derived(viewedSessionKey ? sessions[viewedSessionKey] ?? null : null);
  const chatActive = $derived(currentSession !== null);
  const messages = $derived(currentSession?.messages ?? []);
  const pendingApprovals = $derived(currentSession?.pendingApprovals ?? []);
  const referencedTickets = $derived(currentSession?.referencedTickets ?? []);
  const knownTickets = $derived(mergeReferencedTickets(tickets, referencedTickets));
  const messageQueue = $derived(currentSession?.messageQueue ?? []);
  let inspectingTicket = $state<Ticket | null>(null);
  let creatingTicket = $state(false);
  let focusBeforeCreateTicket: { el: HTMLElement; range: Range | null } | null = null;

  const openCreateTicket = (): void => {
    const el = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const sel = window.getSelection();
    const range = sel && sel.rangeCount > 0 ? sel.getRangeAt(0).cloneRange() : null;
    focusBeforeCreateTicket = el
      ? { el, range: range && el.contains(range.startContainer) ? range : null }
      : null;
    contentSearchOpen = false;
    quickSwitchOpen = false;
    creatingTicket = true;
  };

  // Return the caret to wherever the user was typing (usually the composer) once the modal closes.
  const closeCreateTicket = async (): Promise<void> => {
    creatingTicket = false;
    const target = focusBeforeCreateTicket;
    focusBeforeCreateTicket = null;
    await tick();
    if (!target?.el.isConnected) return;
    target.el.focus({ preventScroll: true });
    // Focusing a contenteditable puts the caret at the start; put it back where the user left it.
    if (target.range && target.el.contains(target.range.startContainer)) {
      const sel = window.getSelection();
      sel?.removeAllRanges();
      sel?.addRange(target.range);
    }
  };
  let contentSearchOpen = $state(false);
  let quickSwitchOpen = $state(false);
  let refsOpen = $state(true);
  let chatFeedRef: ChatFeed | undefined = $state();
  let activeOutlineMsgId = $state<string | null>(null);
  const outlineRequestedKeys = new Set<string>();
  const outlineItems = $derived(buildThreadOutline(messages));
  let pendingAttachments = $state<ChatAttachment[]>([]);
  let previewImage = $state<ChatAttachment | null>(null);
  let uploadingImages = $state(false);
  let draggingImages = $state(false);
  let imageInputEl: HTMLInputElement | undefined = $state();

  const ticketStatusMeta = (status: TicketStatus) =>
    STATUS_COLUMNS.find((c) => c.value === status) ?? STATUS_COLUMNS[0];
  const hasPrompt = $derived(prompt.trim().length > 0 || pendingAttachments.length > 0);
  const streaming = $derived(isSessionStreaming(currentSession));
  const activeProject = $derived(
    projects.find((p) => p.id === selectedProjectId) ?? projects[0] ?? null,
  );
  const activeProvider = $derived(providers.find((p) => p.id === providerId));
  const activeModel = $derived(activeProvider?.models?.find((m) => m.id === modelId));
  const activeModelName = $derived(activeModel?.name ?? modelId);
  // Models such as Cursor Auto expose no effort levels; ignore any effort carried over from a previous selection.
  const activeEffort = $derived<EffortLevel>(
    (activeModel?.efforts?.length ?? 1) > 0
      ? effort
      : ('' as EffortLevel),
  );

  const liveRunningChatIds = $derived(runningChatIds(sessions));

  // Publish currently running chat IDs so the history drawer can show background activity dots.
  $effect(() => {
    onRunningChatsChange?.(liveRunningChatIds);
  });

  // Close Home-scoped overlays if the user navigates away from the Home tab.
  $effect(() => {
    if (!active) {
      contentSearchOpen = false;
      quickSwitchOpen = false;
    }
  });

  // Switch back to the centered Steel home screen (leaving any running chats active in the background).
  let seenResetNonce = 0;
  $effect(() => {
    if (resetNonce !== seenResetNonce) {
      seenResetNonce = resetNonce;
      resetChat();
    }
  });

  // Cancel and drop a live session only when its chat is explicitly deleted from history.
  let seenDeletedChatNonce = 0;
  $effect(() => {
    const req = deletedChatRequest;
    if (!req || req.nonce === seenDeletedChatNonce) return;
    seenDeletedChatNonce = req.nonce;
    const target = sessions[req.chatId];
    if (target?.activeRunId) {
      void CancelRun(target.activeRunId);
    }
    if (target) {
      const next = { ...sessions };
      delete next[req.chatId];
      sessions = next;
    }
    if (viewedSessionKey === req.chatId) {
      viewedSessionKey = null;
      applyDefaultModel();
      onActiveChatChange?.(null);
    }
  });

  // Top-level tickets of the active project feed the @ mention menu and the chip status dots.
  let ticketsRequest = 0;
  const refreshTickets = async (): Promise<Ticket[]> => {
    const projectId = activeProject?.id;
    const request = ++ticketsRequest;
    if (!projectId) {
      tickets = [];
      return tickets;
    }
    try {
      const list = (await ListProjectTickets(projectId)) ?? [];
      if (request === ticketsRequest) tickets = list.filter((t) => !t.parentId);
    } catch (err) {
      console.error(err);
      if (request === ticketsRequest) tickets = [];
    }
    return tickets;
  };

  $effect(() => {
    void activeProject?.id;
    void refreshTickets();
  });

  // Pre-link a ticket as an @ chip when opened from the Kanban card's top-right outgoing arrow.
  let seenOpenTicketNonce = 0;
  $effect(() => {
    const req = openTicketRequest;
    if (!req || req.nonce === seenOpenTicketNonce) return;
    seenOpenTicketNonce = req.nonce;
    void (async () => {
      const ticket =
        tickets.find((t) => t.id === req.ticketId) ??
        (await refreshTickets()).find((t) => t.id === req.ticketId);
      if (ticket) editor?.appendTicket(ticket);
      composerFocused = true;
      editor?.focus();
    })();
  });

  // Pre-select a git worktree directory when launched from GitView's "Chat in Worktree" action.
  let seenOpenWorkDirNonce = 0;
  let lastProjectIdForWorkDir: string | null = null;
  $effect(() => {
    const req = openWorkDirRequest;
    if (req && req.nonce !== seenOpenWorkDirNonce) {
      seenOpenWorkDirNonce = req.nonce;
      lastProjectIdForWorkDir = req.projectId;
      selectedWorkDir = req.workDir;
      gitRevision += 1;
    }
  });

  $effect(() => {
    const projId = selectedProjectId;
    if (projId !== lastProjectIdForWorkDir) {
      lastProjectIdForWorkDir = projId;
      selectedWorkDir = '';
    }
  });

  // Load and resume a persisted chat when selected from the global history drawer (without stopping other chats).
  let seenOpenChatNonce = 0;
  let loadChatSeq = 0;
  $effect(() => {
    const req = openChatRequest;
    if (!req || req.nonce === seenOpenChatNonce) return;
    seenOpenChatNonce = req.nonce;
    void loadChat(req.chatId);
  });

  const syncComposerToSession = (session: ChatSession): void => {
    const proj = projects.find((p) => p.id === session.projectId);
    if (proj) {
      onSelectProject(proj);
    }
    if (session.providerId) providerId = session.providerId;
    if (session.modelId) modelId = session.modelId;
    effort = session.effort;
  };

  const sessionFromDetail = (detail: ChatDetail): ChatSession => ({
    chatId: detail.chat.id,
    projectId: detail.chat.projectId,
    workDir: detail.chat.workDir || '',
    conversationId: detail.chat.conversationId,
    providerId: detail.chat.providerId || providerId,
    modelId: detail.chat.modelId || modelId,
    effort: (detail.chat.effort ?? '') as EffortLevel,
    messages: (detail.messages ?? []).map((m) => {
      const isUser = m.role === 'user';
      const attachments = parseAttachmentsJson(m.attachmentsJson);
      return {
        id: m.id,
        persistedId: m.id,
        role: isUser ? 'user' : 'assistant',
        text: m.text,
        summary: isUser ? m.summary || undefined : undefined,
        attachments: attachments.length > 0 ? attachments : undefined,
        parts: isUser ? undefined : restoreMessageParts(m.partsJson, m.toolsJson, m.text, m.thinking),
        providerId: m.providerId || detail.chat.providerId,
        modelName: m.modelName || detail.chat.modelId,
        // Messages that recorded a provider stored their own effort (empty for effort-less models like Auto).
        effort: m.providerId ? m.effort : detail.chat.effort,
        streaming: false,
        durationSeconds: m.durationSeconds || undefined,
        error: m.error || undefined,
      };
    }),
    pendingApprovals: approvalsFromPending(detail.pendingApprovals),
    referencedTickets: detail.referencedTickets ?? [],
    activeRunId: null,
    activeAssistantMsgId: null,
    starting: false,
    pendingEvents: [],
    messageQueue: (detail.queuedMessages ?? []).map((q) => ({
      id: q.id,
      text: q.text,
      ticketIds: q.ticketIds ?? [],
      attachments: q.attachments && q.attachments.length > 0 ? q.attachments : undefined,
      providerId: q.providerId || detail.chat.providerId || providerId,
      modelId: q.modelId || detail.chat.modelId || modelId,
      modelName: q.modelName || q.modelId || detail.chat.modelId,
      effort: (q.effort ?? '') as EffortLevel,
    })),
    pendingEarlySend: null,
  });

  const loadChat = async (chatId: string): Promise<void> => {
    const seq = ++loadChatSeq;

    // If this chat already has a live session in memory (running, queued, or previously loaded), switch straight to it.
    const existing = sessions[chatId];
    if (existing) {
      instantChatSwitch = true;
      viewedSessionKey = chatId;
      scrollResetNonce += 1;
      syncComposerToSession(existing);
      onActiveChatChange?.(chatId);
      void refreshChatTickets(chatId);
      return;
    }

    try {
      const detail = await GetChat(chatId);
      // Guard against an older fetch resolving after the user already clicked another chat.
      if (seq !== loadChatSeq) return;

      // Another background event or session may have initialized this chat while GetChat was in flight.
      const raced = sessions[detail.chat.id];
      if (raced) {
        instantChatSwitch = true;
        viewedSessionKey = detail.chat.id;
        scrollResetNonce += 1;
        syncComposerToSession(raced);
        onActiveChatChange?.(detail.chat.id);
        return;
      }

      const loadedSession = sessionFromDetail(detail);
      sessions = { ...sessions, [detail.chat.id]: loadedSession };
      instantChatSwitch = true;
      viewedSessionKey = detail.chat.id;
      scrollResetNonce += 1;
      syncComposerToSession(loadedSession);
      onActiveChatChange?.(detail.chat.id);
    } catch (err) {
      console.error(err);
    }
  };

  const parseAttachmentsJson = (raw: string | undefined): ChatAttachment[] => {
    if (!raw || raw === '[]') return [];
    try {
      const parsed = JSON.parse(raw);
      return Array.isArray(parsed) ? (parsed as ChatAttachment[]) : [];
    } catch {
      return [];
    }
  };

  const isAttachableFile = (file: File): boolean =>
    isImageFile(file) || isTabularAttachment(file.name, file.type);

  const attachImageFiles = async (files: File[]): Promise<void> => {
    if (!activeProject) return;
    const valid = files.filter(isAttachableFile);
    if (valid.length === 0) return;

    uploadingImages = true;
    try {
      const saved: ChatAttachment[] = [];
      for (const file of valid) {
        saved.push(await saveAttachmentFile(activeProject.id, file));
      }
      if (saved.length > 0) {
        pendingAttachments = [...pendingAttachments, ...saved];
      }
    } catch (err) {
      console.error('Failed to attach file:', err);
    } finally {
      uploadingImages = false;
    }
  };

  const removePendingAttachment = (id: string): void => {
    pendingAttachments = pendingAttachments.filter((a) => a.id !== id);
  };

  const handleWellDragOver = (e: DragEvent): void => {
    const hasFiles = Array.from(e.dataTransfer?.types ?? []).includes('Files');
    if (hasFiles) {
      e.preventDefault();
      draggingImages = true;
    }
  };

  const handleWellDragLeave = (e: DragEvent): void => {
    if (!e.currentTarget || !(e.relatedTarget instanceof Node) || !(e.currentTarget as HTMLElement).contains(e.relatedTarget)) {
      draggingImages = false;
    }
  };

  const handleWellDrop = (e: DragEvent): void => {
    draggingImages = false;
    const files = Array.from(e.dataTransfer?.files ?? []).filter(isAttachableFile);
    if (files.length > 0) {
      e.preventDefault();
      void attachImageFiles(files);
    }
  };

  const handleFileInputChange = (e: Event): void => {
    const input = e.currentTarget as HTMLInputElement;
    const files = Array.from(input.files ?? []);
    input.value = '';
    if (files.length > 0) {
      void attachImageFiles(files);
    }
  };

  const persistQueue = (chatId: string, queue: readonly QueuedMessage[]): void => {
    if (!chatId) return;
    const payload = queue.map((item) => ({
      id: item.id,
      chatId,
      text: item.text,
      ticketIds: [...item.ticketIds],
      attachments: [...(item.attachments ?? [])],
      providerId: item.providerId,
      modelId: item.modelId,
      modelName: item.modelName,
      effort: item.effort,
      createdAt: '',
    }));
    void ReplaceChatQueuedMessages(chatId, payload).catch(console.error);
  };

  const refreshChatTickets = async (chatId: string): Promise<void> => {
    if (!chatId || !sessions[chatId]) return;
    try {
      const list = (await ListChatTickets(chatId)) ?? [];
      const current = sessions[chatId];
      if (!current) return;
      sessions = {
        ...sessions,
        [chatId]: { ...current, referencedTickets: list },
      };
    } catch (err) {
      console.error(err);
    }
  };

  const refreshAllSessionTickets = async (): Promise<void> => {
    const chatIds = Object.values(sessions)
      .map((s) => s.chatId)
      .filter((id) => id !== '');
    await Promise.all(chatIds.map((id) => refreshChatTickets(id)));
  };

  const applyStreamEvent = (ev: AgentStreamEvent): void => {
    if (!ev) return;
    if (ev.kind === 'approval_resolved' && ev.approvalId) {
      sessions = dismissApprovalInSessions(sessions, ev.approvalId);
      if (ev.approved && ev.action === 'tool' && ev.chatId) {
        void continueWithTool(ev.chatId, ev.tool, ev.reason);
      }
      return;
    }
    if (ev.kind === 'computer_use_status') {
      return;
    }
    if (ev.kind === 'chat_renamed') {
      onHistoryChanged?.();
      return;
    }
    if (ev.kind === 'message_summary' && ev.chatId && ev.partId && ev.delta) {
      const targetKey = Object.keys(sessions).find((k) => sessions[k]?.chatId === ev.chatId);
      if (targetKey) {
        const current = sessions[targetKey];
        const nextMessages = applyMessageSummary(current.messages, ev.partId, ev.delta);
        if (nextMessages !== current.messages) {
          sessions = {
            ...sessions,
            [targetKey]: { ...current, messages: nextMessages },
          };
        }
      }
      return;
    }
    if (ev.kind === 'tickets_changed') {
      void refreshTickets();
      void refreshAllSessionTickets();
      return;
    }
    if (ev.kind === 'projects_changed') {
      onProjectsChanged?.();
      return;
    }
    const key = findSessionKeyForEvent(sessions, ev);
    if (!key) return;
    const target = sessions[key];
    if (!target) return;

    const { session: updated, finished, nextDispatch } = applyEventToSession(target, ev);
    sessions = { ...sessions, [key]: updated };

    if (finished) {
      onHistoryChanged?.();
      void refreshUsage(providerId, true);
      if (
        updated.chatId &&
        (updated.messageQueue !== target.messageQueue ||
          updated.pendingEarlySend !== target.pendingEarlySend)
      ) {
        persistQueue(updated.chatId, updated.messageQueue);
      }
      if (ev.kind === 'done') {
        gitRevision += 1;
      }
      if (nextDispatch) {
        void dispatchPrompt(key, nextDispatch);
      } else if (
        ev.kind === 'done' &&
        updated.messageQueue.length === 0 &&
        !updated.pendingEarlySend
      ) {
        // Only treat a thread as complete once every queued follow-up message has finished.
        onThreadCompleted?.({
          ...ev,
          chatId: ev.chatId || updated.chatId,
        });
      }
    }
  };

  const applyDefaultModel = (): void => {
    const resolved = resolveOverallDefault(providers, modelConfig);
    if (!resolved) return;
    providerId = resolved.providerId;
    modelId = resolved.modelId;
    effort = resolved.effort;
  };

  // Apply the configured overall default model on startup and whenever settings change while idle.
  $effect(() => {
    if (!modelConfigLoaded || providers.length === 0) return;
    void modelConfig;
    if (!chatActive && !streaming) {
      applyDefaultModel();
    }
  });

  // Fetch subscription usage whenever the active provider changes.
  // untrack prevents state writes inside refreshUsage from re-triggering this effect.
  $effect(() => {
    const current = providerId;
    if (!current) return;
    untrack(() => {
      void refreshUsage(current, false);
    });
  });

  // Backfill missing per-message summaries when opening or reaching 5+ messages in a thread.
  $effect(() => {
    const chatId = currentSession?.chatId ?? '';
    if (!chatId || !needsOutlineBackfill(messages)) return;
    const missingSig = messages
      .filter((m) => m.role === 'user' && !m.summary)
      .map((m) => m.persistedId || m.id)
      .join(',');
    const reqKey = `${chatId}:${missingSig}`;
    if (outlineRequestedKeys.has(reqKey)) return;
    outlineRequestedKeys.add(reqKey);
    untrack(() => {
      void EnsureThreadOutline(chatId).catch(() => {
        outlineRequestedKeys.delete(reqKey);
      });
    });
  });

  onMount(() => {
    const off = Events.On('agent:stream', (event) => {
      applyStreamEvent(event.data as AgentStreamEvent);
    });
    const usageTimer = setInterval(() => {
      if (providerId) void refreshUsage(providerId, true);
    }, 3 * 60 * 1000);

    return () => {
      off();
      clearInterval(usageTimer);
    };
  });

  const handleFocusIn = (): void => {
    // Tickets may have been created or moved on the Tasks page since the last refresh.
    if (!composerFocused) void refreshTickets();
    composerFocused = true;
  };

  // Keep selector + title lit while focus stays anywhere inside the prompt box or selector.
  const handleFocusOut = (e: FocusEvent): void => {
    const next = e.relatedTarget as Node | null;
    if (!next || !(e.currentTarget as HTMLElement).contains(next)) {
      composerFocused = false;
    }
  };

  const handleResolveApproval = async (approvalId: string, approved: boolean): Promise<void> => {
    sessions = dismissApprovalInSessions(sessions, approvalId);
    try {
      await ResolveApproval(approvalId, approved);
    } catch (err) {
      console.error(err);
    }
  };

  const handleAnswerQuestion = async (input: QuestionAnswerInput): Promise<void> => {
    try {
      await AnswerQuestion(input);
    } catch (err) {
      console.error(err);
    }
  };

  // Open a fresh composer without cancelling any background running chats.
  // Keep draft text and pending attachments intact across home/thread switches.
  const resetChat = (): void => {
    loadChatSeq += 1;
    instantChatSwitch = false;
    viewedSessionKey = null;
    selectedWorkDir = '';
    inspectingTicket = null;
    previewImage = null;
    applyDefaultModel();
    onActiveChatChange?.(null);
    requestAnimationFrame(() => editor?.focus());
  };

  const handleActiveChatWorkDirChange = async (nextWorkDir: string): Promise<void> => {
    const key = viewedSessionKey;
    const session = key ? sessions[key] : undefined;
    if (!key || !session) {
      selectedWorkDir = nextWorkDir;
      gitRevision += 1;
      return;
    }
    const changed = (session.workDir ?? '') !== nextWorkDir;
    sessions = {
      ...sessions,
      [key]: {
        ...session,
        workDir: nextWorkDir,
        conversationId: changed ? '' : session.conversationId,
      },
    };
    if (session.chatId && changed) {
      try {
        await SetChatWorkDir(session.chatId, nextWorkDir);
      } catch (err) {
        console.error(err);
      }
    }
    gitRevision += 1;
  };

  const stopRun = (): void => {
    if (!viewedSessionKey) return;
    const session = sessions[viewedSessionKey];
    if (!session) return;
    sessions = {
      ...sessions,
      [viewedSessionKey]: { ...session, pendingEarlySend: null, stopRequested: true },
    };
    if (session.activeRunId) {
      void CancelRun(session.activeRunId);
    }
  };

  const hasNonEmptySelection = (): boolean => {
    const activeEl = document.activeElement;
    if (activeEl instanceof HTMLInputElement || activeEl instanceof HTMLTextAreaElement) {
      const start = activeEl.selectionStart ?? 0;
      const end = activeEl.selectionEnd ?? 0;
      if (end > start) return true;
    }
    return (window.getSelection()?.toString().length ?? 0) > 0;
  };

  const handleSelectQuickSwitchChat = (chatId: string): void => {
    quickSwitchOpen = false;
    void loadChat(chatId);
  };

  const handleSelectSearchHit = async (chatId: string, messageId: string): Promise<void> => {
    contentSearchOpen = false;
    await loadChat(chatId);
    if (!messageId) return;
    await tick();
    requestAnimationFrame(() => {
      requestAnimationFrame(() => {
        chatFeedRef?.scrollToMessage(messageId);
      });
    });
  };

  const handleWindowKeydown = (e: KeyboardEvent): void => {
    const otherModalOpen =
      inspectingTicket !== null ||
      creatingTicket ||
      previewImage !== null ||
      (!contentSearchOpen &&
        !quickSwitchOpen &&
        document.querySelector('dialog[open], [aria-modal="true"]') !== null);

    const homeShortcutCtx = {
      active,
      modalOpen: otherModalOpen,
      ctrlKey: e.ctrlKey,
      metaKey: e.metaKey,
      altKey: e.altKey,
      shiftKey: e.shiftKey,
      key: e.key,
      repeat: e.repeat,
    };

    if (shouldOpenThreadSearchOnCtrlShiftF(homeShortcutCtx)) {
      e.preventDefault();
      e.stopPropagation();
      quickSwitchOpen = false;
      contentSearchOpen = true;
      return;
    }

    if (activeProject && shouldCreateTicketOnCtrlShiftT(homeShortcutCtx)) {
      e.preventDefault();
      e.stopPropagation();
      openCreateTicket();
      return;
    }

    if (shouldOpenThreadSwitcherOnCtrlO(homeShortcutCtx)) {
      e.preventDefault();
      e.stopPropagation();
      contentSearchOpen = false;
      quickSwitchOpen = true;
      return;
    }

    if (
      shouldCancelOnCtrlC({
        active,
        streaming,
        modalOpen:
          inspectingTicket !== null ||
          creatingTicket ||
          previewImage !== null ||
          contentSearchOpen ||
          quickSwitchOpen,
        hasTextSelection: hasNonEmptySelection(),
        ctrlKey: e.ctrlKey,
        metaKey: e.metaKey,
        altKey: e.altKey,
        shiftKey: e.shiftKey,
        key: e.key,
        repeat: e.repeat,
      })
    ) {
      e.preventDefault();
      stopRun();
    }
  };

  const dispatchPrompt = async (sessionKey: string, item: QueuedMessage): Promise<void> => {
    const existing = sessions[sessionKey];
    const targetProjectId = existing?.projectId || activeProject?.id;
    if (!targetProjectId) return;

    const now = Date.now().toString(36);
    const userMsg: ChatMessage = {
      id: `u-${now}-${Math.random().toString(36).slice(2, 6)}`,
      role: 'user',
      text: item.text,
      attachments: item.attachments && item.attachments.length > 0 ? item.attachments : undefined,
    };
    const assistantMsgId = `a-${now}-${Math.random().toString(36).slice(2, 6)}`;
    const assistantMsg: ChatMessage = {
      id: assistantMsgId,
      role: 'assistant',
      text: '',
      parts: [],
      providerId: item.providerId,
      modelName: item.modelName,
      effort: item.effort,
      streaming: true,
    };

    const baseSession: ChatSession = existing ?? {
      chatId: '',
      projectId: targetProjectId,
      workDir: selectedWorkDir,
      conversationId: '',
      providerId: item.providerId,
      modelId: item.modelId,
      effort: item.effort,
      messages: [],
      pendingApprovals: [],
      referencedTickets: [],
      activeRunId: null,
      activeAssistantMsgId: null,
      starting: false,
      pendingEvents: [],
      messageQueue: [],
      pendingEarlySend: null,
    };

    const newlyReferenced = item.ticketIds
      .map((id) => tickets.find((t) => t.id === id))
      .filter((t): t is Ticket => Boolean(t));

    const providerSwitched = baseSession.providerId !== '' && baseSession.providerId !== item.providerId;
    const effectiveConversationId = providerSwitched ? '' : baseSession.conversationId;

    const startedSession: ChatSession = {
      ...baseSession,
      conversationId: effectiveConversationId,
      providerId: item.providerId,
      modelId: item.modelId,
      effort: item.effort,
      messages: [...baseSession.messages, userMsg, assistantMsg],
      referencedTickets: mergeReferencedTickets(baseSession.referencedTickets, newlyReferenced),
      activeAssistantMsgId: assistantMsgId,
      starting: true,
      stopRequested: false,
      pendingEvents: [],
    };
    sessions = { ...sessions, [sessionKey]: startedSession };

    try {
      const started = await StartProjectPrompt(
        targetProjectId,
        item.providerId,
        item.modelId,
        item.effort,
        item.text,
        baseSession.chatId,
        effectiveConversationId,
        item.ticketIds,
        item.attachments ?? [],
        baseSession.workDir ?? '',
      );

      const latest = sessions[sessionKey];
      if (!latest) {
        // Chat was deleted while StartProjectPrompt was spawning.
        void CancelRun(started.runId);
        return;
      }

      const buffered = latest.pendingEvents;
      const promotedKey = started.chatId;
      let promoted: ChatSession = {
        ...latest,
        chatId: started.chatId,
        // Keep optimistic IDs stable for streaming and keyed DOM nodes.
        messages: latest.messages.map((msg) => {
          if (msg.id === userMsg.id) return { ...msg, persistedId: started.userMessageId };
          if (msg.id === assistantMsgId) return { ...msg, persistedId: started.assistantMessageId };
          return msg;
        }),
        activeRunId: started.runId,
        starting: false,
        pendingEvents: [],
      };

      const nextSessions = { ...sessions };
      if (promotedKey !== sessionKey) {
        delete nextSessions[sessionKey];
      }
      nextSessions[promotedKey] = promoted;
      sessions = nextSessions;

      if (viewedSessionKey === sessionKey) {
        viewedSessionKey = promotedKey;
        onActiveChatChange?.(started.chatId);
      }
      onHistoryChanged?.();
      if (promoted.messageQueue.length > 0 || promoted.pendingEarlySend) {
        persistQueue(
          started.chatId,
          promoted.pendingEarlySend
            ? [promoted.pendingEarlySend, ...promoted.messageQueue]
            : promoted.messageQueue,
        );
      }
      if (item.ticketIds.length > 0) {
        void refreshChatTickets(started.chatId);
      }

      // Replay any early stream events that belong to this run.
      for (const ev of buffered) {
        if (!ev.runId || ev.runId === started.runId) {
          applyStreamEvent(ev);
        }
      }

      const currentAfterReplay = sessions[promotedKey];
      if (
        (currentAfterReplay?.pendingEarlySend || currentAfterReplay?.stopRequested) &&
        currentAfterReplay.activeRunId
      ) {
        void CancelRun(currentAfterReplay.activeRunId);
      }
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      const latest = sessions[sessionKey];
      if (!latest) return;
      sessions = {
        ...sessions,
        [sessionKey]: {
          ...latest,
          messages: latest.messages.map((m) =>
            m.id === assistantMsgId ? { ...m, streaming: false, error: message } : m,
          ),
          activeRunId: null,
          activeAssistantMsgId: null,
          starting: false,
          pendingEvents: [],
        },
      };
    }
  };

  const handleBranchMessage = async (messageId: string): Promise<void> => {
    const sourceId = currentSession?.chatId;
    if (!sourceId) return;
    const seq = loadChatSeq;
    const branch = await BranchChat(sourceId, messageId);
    onHistoryChanged?.();
    // Don't override a newer navigation while the database was copying the thread.
    if (!active || seq !== loadChatSeq || viewedSessionKey !== sourceId) return;
    await loadChat(branch.id);
    if (viewedSessionKey === branch.id) editor?.focus();
  };

  const handleEditUserMessage = async (
    messageIndex: number,
    nextText: string,
    selection?: EditModelSelection,
  ): Promise<void> => {
    if (!viewedSessionKey || !activeProject) return;
    const sessionKey = viewedSessionKey;
    const target = sessions[sessionKey];
    if (!target || isSessionStreaming(target)) return;
    if (messageIndex < 0 || messageIndex >= target.messages.length) return;
    const orig = target.messages[messageIndex];
    if (!orig || orig.role !== 'user') return;

    const attachments = orig.attachments ? [...orig.attachments] : [];
    const trimmed = nextText.trim();
    if (!trimmed && attachments.length === 0) return;

    const targetProviderId = selection?.providerId ?? providerId;
    const targetModelId = selection?.modelId ?? modelId;
    const targetModelOpt = providers
      .find((p) => p.id === targetProviderId)
      ?.models?.find((m) => m.id === targetModelId);
    const targetModelName = targetModelOpt?.name ?? targetModelId;
    const targetEffort: EffortLevel =
      (targetModelOpt?.efforts?.length ?? 1) > 0
        ? (selection?.effort ?? effort)
        : ('' as EffortLevel);

    if (selection) {
      providerId = targetProviderId;
      modelId = targetModelId;
      effort = targetEffort;
    }

    let remainingApprovals = messageIndex === 0 ? [] : target.pendingApprovals;
    if (target.chatId) {
      try {
        await RewindChatMessages(target.chatId, messageIndex);
        if (messageIndex > 0 && target.pendingApprovals.length > 0) {
          const refreshed = await GetChat(target.chatId);
          remainingApprovals = approvalsFromPending(refreshed.pendingApprovals);
        }
      } catch (err) {
        console.error(err);
        return;
      }
    }

    const latest = sessions[sessionKey];
    if (!latest || isSessionStreaming(latest)) return;

    sessions = {
      ...sessions,
      [sessionKey]: {
        ...latest,
        conversationId: '',
        messages: latest.messages.slice(0, messageIndex),
        pendingApprovals: remainingApprovals,
      },
    };

    const item: QueuedMessage = {
      id: `q-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
      text: trimmed,
      ticketIds: extractTicketIdsFromText(trimmed, knownTickets),
      attachments: attachments.length > 0 ? attachments : undefined,
      providerId: targetProviderId,
      modelId: targetModelId,
      modelName: targetModelName,
      effort: targetEffort,
    };
    void dispatchPrompt(sessionKey, item);
  };

  // Run now when the chat is idle, otherwise wait in its persisted FIFO queue.
  const sendOrQueue = async (sessionKey: string, item: QueuedMessage): Promise<void> => {
    const target = sessions[sessionKey];
    if (!target) return;
    if (!isSessionStreaming(target)) {
      await dispatchPrompt(sessionKey, item);
      return;
    }
    const nextQueue = enqueueMessage(target.messageQueue, item);
    sessions = { ...sessions, [sessionKey]: { ...target, messageQueue: nextQueue } };
    persistQueue(
      target.chatId,
      target.pendingEarlySend ? [target.pendingEarlySend, ...nextQueue] : nextQueue,
    );
  };

  // The agent asked for a # tool and the user allowed it (from the chat card or a notification):
  // resume that chat with the tool enabled, loading it in the background if it isn't open.
  const continueWithTool = async (chatId: string, tool?: string, reason?: string): Promise<void> => {
    const text = toolContinuationPrompt(tool, reason);
    if (!text) return;
    const findKey = () => Object.keys(sessions).find((k) => sessions[k]?.chatId === chatId);
    let key = findKey();
    if (!key) {
      try {
        const detail = await GetChat(chatId);
        key = findKey();
        if (!key) {
          sessions = { ...sessions, [chatId]: sessionFromDetail(detail) };
          key = chatId;
        }
      } catch (err) {
        console.error(err);
        return;
      }
    }
    const target = sessions[key];
    const model = providers
      .find((p) => p.id === target.providerId)
      ?.models?.find((m) => m.id === target.modelId);
    await sendOrQueue(key, {
      id: `q-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
      text,
      ticketIds: [],
      providerId: target.providerId,
      modelId: target.modelId,
      modelName: model?.name ?? target.modelId,
      effort: target.effort,
    });
  };

  const submitPrompt = async (): Promise<void> => {
    const trimmed = prompt.trim();
    const attachments = [...pendingAttachments];
    if ((!trimmed && attachments.length === 0) || !activeProject) return;

    const item: QueuedMessage = {
      id: `q-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
      text: trimmed,
      ticketIds: [...selectedTicketIds],
      attachments: attachments.length > 0 ? attachments : undefined,
      providerId,
      modelId,
      modelName: activeModelName,
      effort: activeEffort,
    };
    editor?.clear();
    pendingAttachments = [];

    if (viewedSessionKey && sessions[viewedSessionKey]) {
      await sendOrQueue(viewedSessionKey, item);
      return;
    }

    const tempKey = `pending-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`;
    viewedSessionKey = tempKey;
    await dispatchPrompt(tempKey, item);
  };

  const sendQueuedEarly = (id: string): void => {
    if (!viewedSessionKey) return;
    const target = sessions[viewedSessionKey];
    if (!target) return;

    const { removed, rest } = removeQueued(target.messageQueue, id);
    if (!removed) return;

    if (isSessionStreaming(target)) {
      const nextQueue = target.pendingEarlySend ? [target.pendingEarlySend, ...rest] : rest;
      sessions = {
        ...sessions,
        [viewedSessionKey]: {
          ...target,
          messageQueue: nextQueue,
          pendingEarlySend: removed,
        },
      };
      persistQueue(target.chatId, [removed, ...nextQueue]);
      if (target.activeRunId) {
        void CancelRun(target.activeRunId);
      }
      return;
    }

    sessions = {
      ...sessions,
      [viewedSessionKey]: { ...target, messageQueue: rest },
    };
    persistQueue(target.chatId, rest);
    void dispatchPrompt(viewedSessionKey, removed);
  };

  const editQueuedMessage = (id: string): void => {
    if (!viewedSessionKey || prompt.trim().length > 0 || pendingAttachments.length > 0) return;
    const target = sessions[viewedSessionKey];
    if (!target) return;
    const { removed, rest } = removeQueued(target.messageQueue, id);
    if (!removed) return;
    sessions = {
      ...sessions,
      [viewedSessionKey]: { ...target, messageQueue: rest },
    };
    persistQueue(
      target.chatId,
      target.pendingEarlySend ? [target.pendingEarlySend, ...rest] : rest,
    );
    providerId = removed.providerId;
    modelId = removed.modelId;
    effort = removed.effort;
    pendingAttachments = [...(removed.attachments ?? [])];
    editor?.setText(removed.text);
  };

  const updateViewedQueue = (update: (queue: QueuedMessage[]) => QueuedMessage[]): void => {
    if (!viewedSessionKey) return;
    const target = sessions[viewedSessionKey];
    if (!target) return;
    const next = update(target.messageQueue);
    if (next === target.messageQueue) return;
    sessions = {
      ...sessions,
      [viewedSessionKey]: { ...target, messageQueue: next },
    };
    persistQueue(
      target.chatId,
      target.pendingEarlySend ? [target.pendingEarlySend, ...next] : next,
    );
  };

</script>

<svelte:window onkeydown={handleWindowKeydown} />

<main class="home" class:chat-mode={chatActive} class:instant-chat={instantChatSwitch}>
  {#if loaded && projects.length === 0}
    <div class="spacer top-spacer" aria-hidden="true"></div>
    <Title active={pickHovered} />
    <div class="empty-action">
      <button
        type="button"
        class="pick-btn"
        aria-label="Select a project directory"
        disabled={picking}
        onmouseenter={() => (pickHovered = true)}
        onmouseleave={() => (pickHovered = false)}
        onfocus={() => (pickHovered = true)}
        onblur={() => (pickHovered = false)}
        onclick={onAddProject}
      >
        <svg viewBox="0 0 20 20" fill="none" aria-hidden="true">
          <line class="groove" x1="4" y1="10" x2="16" y2="10" />
          <line class="groove" x1="10" y1="4" x2="10" y2="16" />
          <line class="leds" x1="4" y1="10" x2="16" y2="10" />
          <line class="leds" x1="10" y1="4" x2="10" y2="16" />
        </svg>
      </button>
      <span class="pick-label" aria-hidden="true">select a project dir</span>
    </div>
    <div class="spacer bottom-spacer" aria-hidden="true"></div>
  {:else if loaded}
    <div class="spacer top-spacer" aria-hidden="true"></div>

    <div class="title-stage" class:hidden={chatActive} aria-hidden={chatActive}>
      <Title active={composerFocused && !chatActive} />
    </div>

    {#if chatActive && referencedTickets.length > 0}
      <aside
        class="refs-rail"
        class:collapsed={!refsOpen}
        aria-label="Referenced tickets"
      >
        <button
          type="button"
          class="refs-toggle"
          aria-expanded={refsOpen}
          onclick={() => (refsOpen = !refsOpen)}
        >
          <span class="refs-title">TICKETS</span>
          <span class="refs-count">[ {referencedTickets.length} ]</span>
          <svg
            class="refs-chevron"
            class:open={refsOpen}
            viewBox="0 0 12 12"
            fill="none"
            aria-hidden="true"
          >
            <path d="M2.5 4.25L6 7.75L9.5 4.25" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round" />
          </svg>
        </button>

        <div class="refs-body" inert={!refsOpen} aria-hidden={!refsOpen}>
          <div class="refs-body-inner">
            <ul class="refs-list">
              {#each referencedTickets as ticket, idx (ticket.id)}
                {@const st = ticketStatusMeta(ticket.status)}
                <li class="refs-item">
                  <button
                    type="button"
                    class="refs-link"
                    class:is-closed={ticket.status === 'done' || ticket.status === 'cancelled'}
                    style="--st-color: {st.color}; --st-glow: {st.glow}; --i: {Math.min(idx, 10)}"
                    title={`${ticket.title} - ${st.label}`}
                    onclick={() => (inspectingTicket = ticket)}
                  >
                    <span class="refs-bullet" aria-hidden="true"></span>
                    <span class="refs-label">{ticket.title}</span>
                  </button>
                </li>
              {/each}
            </ul>
          </div>
        </div>
      </aside>
    {/if}

    {#if chatActive && outlineItems.length > 0}
      <ThreadOutlineRail
        sessionKey={viewedSessionKey ?? ''}
        items={outlineItems}
        activeMessageId={activeOutlineMsgId}
        onJump={(id) => chatFeedRef?.scrollToMessage(id)}
      />
    {/if}

    <div class="chat-stage" class:visible={chatActive}>
      {#if chatActive}
        <ChatFeed
          bind:this={chatFeedRef}
          sessionKey={viewedSessionKey ?? ''}
          {scrollResetNonce}
          projectId={activeProject?.id ?? ''}
          workDir={currentSession?.workDir ?? ''}
          {messages}
          approvals={pendingApprovals}
          tickets={knownTickets}
          {providers}
          {providerId}
          {modelId}
          {effort}
          {modelConfig}
          {streaming}
          onResolveApproval={handleResolveApproval}
          onAnswerQuestion={handleAnswerQuestion}
          onInspectTicket={(ticket) => (inspectingTicket = ticket)}
          onPreviewImage={(attachment) => (previewImage = attachment)}
          onEditUserMessage={handleEditUserMessage}
          onBranchMessage={handleBranchMessage}
          onActiveUserMessageChange={(id) => (activeOutlineMsgId = id)}
        />
      {/if}
    </div>

    <div
      class="composer"
      class:docked={chatActive}
      onfocusin={handleFocusIn}
      onfocusout={handleFocusOut}
    >
      <MessageQueueBar
        items={messageQueue}
        {streaming}
        canEdit={!hasPrompt}
        onSendEarly={sendQueuedEarly}
        onEdit={editQueuedMessage}
        onMove={(id, step) => updateViewedQueue((queue) => moveQueued(queue, id, step))}
        onRemove={(id) => updateViewedQueue((queue) => removeQueued(queue, id).rest)}
        onClear={() => updateViewedQueue(() => [])}
      />

      <div
        class="etched-well"
        class:drop-active={draggingImages}
        role="region"
        aria-label="Prompt composer"
        ondragover={handleWellDragOver}
        ondragleave={handleWellDragLeave}
        ondrop={handleWellDrop}
      >
        {#if pendingAttachments.length > 0 || uploadingImages}
          <div class="att-strip" aria-label="Attached files">
            {#each pendingAttachments as att (att.id)}
              {#if isTabularAttachment(att.name, att.mimeType)}
                {@const fmt = detectTabularFormatFromPath(att.name) ?? 'csv'}
                <div class="att-chip tabular" title={att.name}>
                  <span class="att-tab-fmt fmt-{fmt}">{fmt.toUpperCase()}</span>
                  <span class="att-tab-name">{att.name}</span>
                  <button
                    type="button"
                    class="att-remove"
                    aria-label={`Remove ${att.name}`}
                    onclick={() => removePendingAttachment(att.id)}
                  >
                    ×
                  </button>
                </div>
              {:else}
                <div class="att-chip" title={att.name}>
                  <button
                    type="button"
                    class="att-preview"
                    aria-label={`Preview ${att.name}`}
                    aria-haspopup="dialog"
                    onclick={() => (previewImage = att)}
                  >
                    <img src={att.url} alt={att.name} />
                  </button>
                  <button
                    type="button"
                    class="att-remove"
                    aria-label={`Remove ${att.name}`}
                    onclick={() => removePendingAttachment(att.id)}
                  >
                    ×
                  </button>
                </div>
              {/if}
            {/each}
            {#if uploadingImages}
              <div class="att-loading" aria-label="Attaching file">…</div>
            {/if}
          </div>
        {/if}

        <div class="prompt-slot">
          {#if !prompt && !chatActive}
            <!-- Solid Space Grotesk etching stays visible so the text never dims darker than #3f3f46. -->
            <span class="placeholder placeholder-etch" aria-hidden="true">Describe what you want to build...</span>
            <span class="placeholder-led-wrap" aria-hidden="true">
              <span class="placeholder placeholder-led">Describe what you want to build...</span>
            </span>
          {/if}

          <PromptEditor
            bind:this={editor}
            bind:text={prompt}
            bind:ticketIds={selectedTicketIds}
            {tickets}
            supportsImageGeneration={activeProvider?.supportsImageGeneration}
            rows={chatActive ? 2 : 7}
            compact={chatActive}
            dropUp={chatActive}
            ariaLabel="Project prompt"
            onSubmit={() => void submitPrompt()}
            onInspectTicket={(ticket) => (inspectingTicket = ticket)}
            onAttachImages={(files) => void attachImageFiles(files)}
          />
        </div>

        <input
          bind:this={imageInputEl}
          type="file"
          accept="image/*,.csv,.tsv,.xlsx,text/csv,text/tab-separated-values,application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
          multiple
          class="sr-file-input"
          onchange={handleFileInputChange}
        />

        <div class="well-footer">
          <div class="well-left">
            <ProviderUsageRing
              {providerId}
              usage={activeUsage}
              loading={activeUsageLoading}
              onRefresh={() => void refreshUsage(providerId, true)}
            />
            <AgentSelector
              inline
              {providers}
              {providerId}
              {modelId}
              {effort}
              {modelConfig}
              onChange={(next) => {
                providerId = next.providerId;
                modelId = next.modelId;
                effort = next.effort;
              }}
            />
            <button
              type="button"
              class="attach-img-btn"
              aria-label="Attach image or table file"
              title="Attach image, CSV, TSV, or XLSX (or paste / drag & drop)"
              disabled={!activeProject || uploadingImages}
              onmousedown={(e) => e.preventDefault()}
              onclick={() => imageInputEl?.click()}
            >
              <svg viewBox="0 0 16 16" fill="none" aria-hidden="true">
                <rect x="2" y="3" width="12" height="10" rx="1.8" stroke="currentColor" stroke-width="1.3" />
                <circle cx="5.75" cy="6.5" r="1.15" fill="currentColor" />
                <path d="M2.5 11.25L6.2 7.8L9 10.35L10.9 8.6L13.5 11.25" stroke="currentColor" stroke-width="1.25" stroke-linecap="round" stroke-linejoin="round" />
              </svg>
            </button>
            {#if chatActive && activeProject}
              <GitBranchSelector
                projectId={activeProject.id}
                workDir={currentSession?.workDir ?? ''}
                revision={gitRevision}
                compact={true}
                dropUp={true}
                warnWorktreeSwitch={true}
                disabled={streaming}
                disabledReason="Wait for the current turn to finish before switching branches or worktrees"
                onWorkDirChange={handleActiveChatWorkDirChange}
                onReturnFocus={() => editor?.focus()}
              />
            {/if}
          </div>

          {#if hasPrompt || streaming}
            <div class="composer-actions">
              {#if hasPrompt}
                <button
                  type="button"
                  class="submit-arrow"
                  aria-label={streaming ? 'Queue message' : 'Submit prompt'}
                  title={streaming ? 'Queue message (Enter)' : 'Submit prompt'}
                  onmousedown={(e) => e.preventDefault()}
                  onclick={submitPrompt}
                >
                  <svg viewBox="0 0 14 14" fill="none" aria-hidden="true">
                    <line class="groove" x1="2" y1="7" x2="11.5" y2="7" />
                    <path class="groove" d="M7.5 3L11.5 7L7.5 11" />
                    <line class="leds leds-shaft" x1="2" y1="7" x2="11.5" y2="7" />
                    <path class="leds leds-head" d="M7.5 3L11.5 7L7.5 11" />
                  </svg>
                </button>
              {/if}

              {#if streaming}
                <button
                  type="button"
                  class="stop-btn"
                  aria-label="Stop response"
                  title="Stop response (Ctrl+C)"
                  onmousedown={(e) => e.preventDefault()}
                  onclick={stopRun}
                >
                  <svg viewBox="0 0 12 12" fill="none" aria-hidden="true">
                    <rect class="stop-groove" x="2.5" y="2.5" width="7" height="7" rx="1.2" />
                    <rect class="stop-leds" x="2.5" y="2.5" width="7" height="7" rx="1.2" />
                  </svg>
                </button>
              {/if}
            </div>
          {/if}
        </div>
      </div>

      {#if !chatActive}
        <div class="below-selectors" class:open={composerFocused}>
          <ProjectSelector
            {projects}
            {selectedProjectId}
            open={composerFocused}
            onSelect={onSelectProject}
            onReturnFocus={() => editor?.focus()}
          />
          {#if activeProject}
            <div class="home-git-slot">
              <GitBranchSelector
                projectId={activeProject.id}
                workDir={selectedWorkDir}
                revision={gitRevision}
                etched={true}
                align="right"
                visible={composerFocused}
                onWorkDirChange={(nextDir) => (selectedWorkDir = nextDir)}
                onReturnFocus={() => editor?.focus()}
              />
            </div>
          {/if}
        </div>
      {/if}
    </div>

    <div class="spacer bottom-spacer" aria-hidden="true"></div>
  {/if}
</main>

{#if previewImage}
  <ImageLightbox attachment={previewImage} onClose={() => (previewImage = null)} />
{/if}

{#if inspectingTicket && activeProject}
  <TaskModal
    projectId={inspectingTicket.projectId || activeProject.id}
    ticket={inspectingTicket}
    onSaved={() => {
      inspectingTicket = null;
      void refreshTickets();
      void refreshAllSessionTickets();
    }}
    onCancel={() => (inspectingTicket = null)}
  />
{/if}

{#if creatingTicket && activeProject}
  <TaskModal
    projectId={activeProject.id}
    onSaved={() => {
      void closeCreateTicket();
      void refreshTickets();
    }}
    onCancel={() => void closeCreateTicket()}
  />
{/if}

<ThreadContentSearchModal
  open={contentSearchOpen}
  onSelectHit={(chatId, messageId) => void handleSelectSearchHit(chatId, messageId)}
  onClose={() => (contentSearchOpen = false)}
/>

<ThreadQuickSwitcher
  open={quickSwitchOpen}
  activeChatId={currentSession?.chatId ?? null}
  runningChatIds={liveRunningChatIds}
  onSelectChat={handleSelectQuickSwitchChat}
  onClose={() => (quickSwitchOpen = false)}
/>

<style>
  .home {
    position: relative;
    flex: 1 1 auto;
    min-height: 0;
    display: flex;
    flex-direction: column;
    align-items: center;
    padding: 8px 24px 20px;
    overflow: hidden;
  }

  /* Boxless etched referenced tickets list carved directly onto the zinc-900 left gutter. */
  .refs-rail {
    position: absolute;
    top: 16px;
    left: 20px;
    width: 210px;
    max-height: calc(100% - 96px);
    z-index: 6;
    display: flex;
    flex-direction: column;
  }

  .refs-toggle {
    flex: 0 0 auto;
    width: 100%;
    padding: 2px 2px 6px;
    border: none;
    background: transparent;
    display: flex;
    align-items: center;
    gap: 6px;
    cursor: pointer;
    user-select: none;
    color: #71717a;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.9),
      0 0.75px 0 rgba(255, 255, 255, 0.1);
    transition: color 160ms ease, text-shadow 160ms ease;
  }

  .refs-toggle:is(:hover, :focus-visible) {
    outline: none;
    color: #e4e4e7;
    text-shadow:
      0 0 3px rgba(228, 228, 231, 0.32),
      0 0 7px rgba(161, 161, 170, 0.16);
  }

  .refs-title {
    font-size: 9.5px;
    font-weight: 600;
    letter-spacing: 0.14em;
    color: inherit;
  }

  .refs-count {
    font-size: 9.5px;
    letter-spacing: 0.08em;
    font-variant-numeric: tabular-nums;
    color: #52525b;
    transition: color 160ms ease;
  }

  .refs-toggle:is(:hover, :focus-visible) .refs-count {
    color: #a1a1aa;
  }

  .refs-chevron {
    margin-left: auto;
    width: 11px;
    height: 11px;
    color: #52525b;
    transform: rotate(-90deg);
    transition: transform 240ms cubic-bezier(0.22, 1, 0.36, 1), color 160ms ease;
  }

  .refs-chevron.open {
    transform: rotate(0deg);
  }

  .refs-toggle:is(:hover, :focus-visible) .refs-chevron {
    color: #a1a1aa;
  }

  .refs-body {
    display: grid;
    grid-template-rows: 1fr;
    opacity: 1;
    min-height: 0;
    transition:
      grid-template-rows 240ms cubic-bezier(0.22, 1, 0.36, 1),
      opacity 180ms ease;
  }

  .refs-rail.collapsed .refs-body {
    grid-template-rows: 0fr;
    opacity: 0;
  }

  .refs-body-inner {
    min-height: 0;
    overflow: hidden;
    display: flex;
    flex-direction: column;
  }

  .refs-list {
    list-style: none;
    margin: 0;
    padding: 4px 2px 8px;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 8px;
    overflow-y: auto;
    min-height: 0;
  }

  .refs-list::-webkit-scrollbar {
    width: 4px;
  }

  .refs-list::-webkit-scrollbar-track {
    background: transparent;
  }

  .refs-list::-webkit-scrollbar-thumb {
    background: #27272a;
    border-radius: 3px;
  }

  .refs-item {
    width: 100%;
    min-width: 0;
  }

  .refs-link {
    max-width: 100%;
    padding: 1px 0;
    border: none;
    background: transparent;
    display: inline-flex;
    align-items: center;
    gap: 8px;
    text-align: left;
    cursor: pointer;
    font: inherit;
    font-size: 12.5px;
    font-weight: 500;
    letter-spacing: 0.01em;
    color: #8b8b96;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.85),
      0 0.75px 0 rgba(255, 255, 255, 0.09);
    user-select: none;
    opacity: 0;
    clip-path: inset(-12px 100% -12px -12px);
    animation: refs-etch-in 240ms cubic-bezier(0.22, 1, 0.36, 1) calc(var(--i) * 40ms) forwards;
    transition: color 160ms ease, text-shadow 160ms ease, opacity 160ms ease;
  }

  @keyframes refs-etch-in {
    from {
      opacity: 0;
      clip-path: inset(-12px 100% -12px -12px);
    }
    to {
      opacity: 1;
      clip-path: inset(-12px -12px -12px -12px);
    }
  }

  .refs-link.is-closed {
    color: #71717a;
  }

  .refs-link:is(:hover, :focus-visible) {
    color: #f4f4f5;
    text-shadow:
      0 0 3px rgba(244, 244, 245, 0.3),
      0 0 7px rgba(161, 161, 170, 0.16);
    outline: none;
  }

  .refs-bullet {
    width: 5px;
    height: 5px;
    flex: 0 0 auto;
    border-radius: 50%;
    background: var(--st-color);
    opacity: 0.85;
    box-shadow: 0 0 4px var(--st-glow);
    transition: opacity 160ms ease, box-shadow 160ms ease, background-color 160ms ease;
  }

  .refs-link:is(:hover, :focus-visible) .refs-bullet {
    opacity: 1;
    box-shadow:
      0 0 4px var(--st-color),
      0 0 8px var(--st-glow);
  }

  .refs-label {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  /* Below 1240px the side gutters are narrower than 210px, so dock cleanly in-flow as a horizontal etched list. */
  @media (max-width: 1239px) {
    .refs-rail {
      position: relative;
      top: auto;
      left: auto;
      flex: 0 0 auto;
      width: min(740px, 100%);
      max-height: 120px;
      margin-bottom: 6px;
      z-index: 2;
    }

    .refs-list {
      flex-direction: row;
      flex-wrap: wrap;
      gap: 8px 14px;
      padding: 2px 2px 6px;
      max-height: 82px;
    }

    .refs-item {
      width: auto;
      max-width: 100%;
    }

    .refs-label {
      max-width: 220px;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .refs-link {
      animation: none;
      opacity: 1;
      clip-path: none;
    }

    .refs-body,
    .refs-chevron {
      transition: none;
    }
  }

  /* Interpolated flex spacers smoothly glide the prompt box from optical center to bottom on send. */
  .spacer {
    flex-basis: 0;
    min-height: 0;
    transition: flex-grow 420ms cubic-bezier(0.22, 1, 0.36, 1);
  }

  .top-spacer {
    flex-grow: 1;
  }

  .bottom-spacer {
    /* Slightly larger bottom weight keeps title + prompt box at optical center when idle. */
    flex-grow: 1.35;
  }

  .home.chat-mode .top-spacer,
  .home.chat-mode .bottom-spacer {
    flex-grow: 0;
  }

  .title-stage {
    flex: 0 0 auto;
    max-height: 120px;
    opacity: 1;
    transform: translateY(0);
    transition:
      opacity 280ms ease,
      transform 340ms cubic-bezier(0.22, 1, 0.36, 1),
      max-height 380ms cubic-bezier(0.22, 1, 0.36, 1);
  }

  .title-stage.hidden {
    opacity: 0;
    transform: translateY(-16px);
    max-height: 0;
    overflow: hidden;
    pointer-events: none;
  }

  .chat-stage {
    width: min(740px, 100%);
    flex: 0 1 0;
    min-height: 0;
    opacity: 0;
    transform: translateY(14px);
    overflow: hidden;
    pointer-events: none;
    transition:
      flex-grow 420ms cubic-bezier(0.22, 1, 0.36, 1),
      opacity 300ms ease 110ms,
      transform 380ms cubic-bezier(0.22, 1, 0.36, 1) 80ms;
  }

  .chat-stage.visible {
    flex-grow: 1;
    opacity: 1;
    transform: translateY(0);
    pointer-events: auto;
    margin-bottom: 12px;
  }

  /* Skip layout-animating flex-grow/max-height transitions when jumping straight into an existing thread from history. */
  .home.instant-chat .spacer,
  .home.instant-chat .title-stage {
    transition: none;
  }

  .home.instant-chat .chat-stage {
    transition: opacity 120ms ease;
    transform: none;
  }

  .empty-action {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 14px;
  }

  /* Carved circular pocket matching .etched-well, with LED-strip plus icon on hover. */
  .pick-btn {
    width: 68px;
    height: 68px;
    padding: 0;
    border-radius: 50%;
    background: #141417;
    border: 1px solid #09090b;
    box-shadow:
      inset 0 2px 6px rgba(0, 0, 0, 0.6),
      0 1px 0 rgba(255, 255, 255, 0.09);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    cursor: pointer;
    transition: transform 90ms ease;
  }

  .pick-btn:active {
    transform: translateY(0.5px);
  }

  .pick-btn:focus-visible {
    outline: 1px solid rgba(255, 255, 255, 0.25);
    outline-offset: 4px;
  }

  .pick-btn svg {
    width: 22px;
    height: 22px;
    overflow: visible;
  }

  .pick-btn .groove {
    stroke: #52525b;
    stroke-width: 1.7;
    stroke-linecap: round;
    filter: drop-shadow(0 -1px 0 rgba(0, 0, 0, 0.95))
      drop-shadow(0 0.75px 0 rgba(255, 255, 255, 0.2));
    transition: stroke 180ms ease, opacity 180ms ease, filter 180ms ease;
  }

  /* Arm length = 12.0 -> 4 * 2.99 = 11.96 places 5 symmetric LED dots across each arm including center. */
  .pick-btn .leds {
    stroke: #f4f4f5;
    stroke-width: 1.85;
    stroke-linecap: round;
    stroke-dasharray: 0.01 2.98;
    opacity: 0;
    transition: opacity 180ms ease, filter 180ms ease;
  }

  .pick-btn:is(:hover, :focus-visible) .groove {
    stroke: #a1a1aa;
    opacity: 0.45;
    filter: drop-shadow(0 0 3px rgba(212, 212, 216, 0.4));
  }

  .pick-btn:is(:hover, :focus-visible) .leds {
    opacity: 1;
    filter: drop-shadow(0 0 2px rgba(244, 244, 245, 0.95))
      drop-shadow(0 0 8px rgba(212, 212, 216, 0.6));
  }

  .pick-label {
    font-size: 13px;
    letter-spacing: 0.02em;
    color: #e4e4e7;
    text-shadow:
      0 0 4px rgba(244, 244, 245, 0.55),
      0 0 10px rgba(212, 212, 216, 0.35);
    opacity: 0;
    pointer-events: none;
    user-select: none;
    transition: opacity 200ms ease;
  }

  .pick-btn:is(:hover, :focus-visible) + .pick-label {
    opacity: 1;
  }

  .composer {
    position: relative;
    flex: 0 0 auto;
    /* 640px is 1/3 of 1920px (1080p) and 2/3 of 960px (half-screen), shrinking cleanly below that. */
    width: min(640px, 100%);
    display: flex;
    flex-direction: column;
    transition: width 380ms cubic-bezier(0.22, 1, 0.36, 1);
  }

  .composer.docked {
    width: min(740px, 100%);
  }

  .below-selectors {
    position: absolute;
    top: calc(100% + 10px);
    left: 0;
    right: 0;
    z-index: 20;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    pointer-events: none;
  }

  .below-selectors.open {
    pointer-events: auto;
  }

  .home-git-slot {
    margin-left: auto;
    min-width: 0;
  }

  /* Override ProjectSelector's own absolute offset so it flows inside the below-composer row. */
  .below-selectors :global(.selector-shell) {
    position: relative;
    top: auto;
    left: auto;
  }

  .etched-well {
    position: relative;
    width: 100%;
    display: flex;
    flex-direction: column;
    border-radius: 10px;
    background: #141417;
    border: 1px solid #09090b;
    box-shadow:
      inset 0 2px 5px rgba(0, 0, 0, 0.55),
      0 1px 0 rgba(255, 255, 255, 0.09);
    transition: border-color 140ms ease, box-shadow 140ms ease;
  }

  .etched-well.drop-active {
    border-color: rgba(192, 132, 252, 0.65);
    box-shadow:
      inset 0 2px 5px rgba(0, 0, 0, 0.55),
      0 0 0 1px rgba(192, 132, 252, 0.3);
  }

  .prompt-slot {
    position: relative;
    width: 100%;
    display: flex;
    flex-direction: column;
  }

  .sr-file-input {
    display: none;
  }

  .att-strip {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    padding: 12px 14px 2px;
  }

  .att-chip {
    position: relative;
    width: 54px;
    height: 54px;
    border-radius: 8px;
    overflow: hidden;
    border: 1px solid rgba(255, 255, 255, 0.12);
    background: #18181b;
    flex: 0 0 auto;
  }

  .att-preview {
    display: block;
    width: 100%;
    height: 100%;
    padding: 0;
    border: none;
    border-radius: inherit;
    background: transparent;
    cursor: zoom-in;
    outline-offset: -2px;
  }

  .att-preview img {
    width: 100%;
    height: 100%;
    object-fit: cover;
    display: block;
  }

  .att-chip.tabular {
    width: auto;
    max-width: 220px;
    height: 36px;
    padding: 0 24px 0 9px;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    background: #141417;
  }

  .att-tab-fmt {
    flex: 0 0 auto;
    padding: 1px 4px;
    border-radius: 4px;
    font-size: 8.5px;
    font-weight: 600;
    letter-spacing: 0.1em;
    border: 1px solid rgba(255, 255, 255, 0.08);
  }

  .att-tab-fmt.fmt-tsv {
    color: #93c5fd;
    border-color: rgba(96, 165, 250, 0.28);
    background: rgba(96, 165, 250, 0.08);
  }

  .att-tab-fmt.fmt-csv {
    color: #fcd34d;
    border-color: rgba(251, 191, 36, 0.28);
    background: rgba(251, 191, 36, 0.08);
  }

  .att-tab-fmt.fmt-xlsx {
    color: #86efac;
    border-color: rgba(74, 222, 128, 0.28);
    background: rgba(74, 222, 128, 0.08);
  }

  .att-tab-name {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: 11.5px;
    color: #d4d4d8;
  }

  .att-chip.tabular .att-remove {
    top: 50%;
    right: 5px;
    transform: translateY(-50%);
    opacity: 0.7;
  }

  .att-remove {
    position: absolute;
    top: 3px;
    right: 3px;
    width: 16px;
    height: 16px;
    padding: 0;
    border: none;
    border-radius: 999px;
    background: rgba(9, 9, 11, 0.85);
    color: #e4e4e7;
    font-size: 12px;
    line-height: 1;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    cursor: pointer;
    opacity: 0;
    transition: opacity 120ms ease, color 120ms ease;
  }

  .att-chip:hover .att-remove,
  .att-chip:focus-within .att-remove {
    opacity: 1;
  }

  .att-remove:hover {
    color: #f87171;
  }

  .att-loading {
    width: 54px;
    height: 54px;
    border-radius: 8px;
    border: 1px dashed rgba(255, 255, 255, 0.16);
    display: flex;
    align-items: center;
    justify-content: center;
    color: #71717a;
    font-size: 14px;
  }

  .attach-img-btn {
    width: 24px;
    height: 24px;
    padding: 0;
    border: none;
    border-radius: 6px;
    background: transparent;
    color: #52525b;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    cursor: pointer;
    transition: color 140ms ease, background 140ms ease;
  }

  .attach-img-btn svg {
    width: 15px;
    height: 15px;
  }

  .attach-img-btn:hover:not(:disabled) {
    color: #e4e4e7;
    background: rgba(255, 255, 255, 0.05);
  }

  .attach-img-btn:disabled {
    opacity: 0.4;
    cursor: default;
  }

  .well-footer {
    height: 36px;
    padding: 0 10px 4px 12px;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    flex: 0 0 auto;
  }

  .well-left {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    opacity: 0;
    pointer-events: none;
    transition: opacity 180ms ease;
  }

  .etched-well:is(:hover, :focus-within, :active, .drop-active) .well-left,
  .etched-well:has(:global(.menu-open), :global(.git-popover)) .well-left {
    opacity: 1;
    pointer-events: auto;
  }

  /* Mirrors PromptEditor's text metrics so the placeholder sits exactly where typed text starts. */
  .placeholder {
    font-size: 14.5px;
    line-height: 1.6;
    letter-spacing: -0.01em;
    padding: 16px 18px 6px 18px;
  }

  .placeholder {
    position: absolute;
    inset: 0;
    pointer-events: none;
    user-select: none;
  }

  .placeholder-etch {
    color: #3f3f46;
  }

  /* Two-layer bloom on the wrapper gives each masked LED diode its own halo like the titlebar buttons. */
  .placeholder-led-wrap {
    position: absolute;
    inset: 0;
    pointer-events: none;
    opacity: 0;
    filter: drop-shadow(0 0 1.5px rgba(212, 212, 218, 0.7))
      drop-shadow(0 0 5px rgba(161, 161, 170, 0.35));
    transition: opacity 200ms ease;
  }

  /* Narrow stepped LED-diode chase (3px circular dot grid, 210px continuous tile) over Space Grotesk. */
  .placeholder-led {
    color: transparent;
    /* High peak inside the tiny dots keeps overall brightness muted since ~75% of the grid is dark gap. */
    background-image: linear-gradient(
      90deg,
      transparent 39%,
      rgba(212, 212, 218, 0.4) 45%,
      rgba(220, 220, 226, 0.88) 50%,
      rgba(212, 212, 218, 0.4) 55%,
      transparent 61%
    );
    background-size: 210px 100%;
    background-repeat: repeat-x;
    background-position: 0 0;
    background-clip: text;
    /* 3px x 3px circular diode grid with transparent gaps so vertical stems break into discrete beads. */
    mask-image: radial-gradient(circle, #000 0px, #000 0.85px, transparent 1.15px);
    mask-size: 3px 3px;
    /* Keep the wave running on the element itself so fading out on blur/unhover never snaps back to 0. */
    animation: led-wave 5.2s steps(70, end) infinite;
  }

  .etched-well:is(:hover, :focus-within) .placeholder-led-wrap {
    opacity: 1;
  }

  @keyframes led-wave {
    from {
      background-position: 0 0;
    }
    to {
      background-position: 210px 0;
    }
  }

  /* Submit/queue arrow and stop control seated on the right of .well-footer. */
  .composer-actions {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    margin-left: auto;
  }

  .submit-arrow,
  .stop-btn {
    width: 28px;
    height: 28px;
    padding: 0;
    border: none;
    background: transparent;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    cursor: pointer;
    animation: arrow-in 180ms ease forwards;
    transition: transform 90ms ease;
  }

  @keyframes arrow-in {
    from {
      opacity: 0;
      transform: translateX(-3px);
    }
    to {
      opacity: 1;
      transform: translateX(0);
    }
  }

  .submit-arrow:active,
  .stop-btn:active {
    transform: translateY(0.5px);
  }

  .submit-arrow:focus-visible,
  .stop-btn:focus-visible {
    outline: 1px solid rgba(255, 255, 255, 0.25);
    outline-offset: -2px;
    border-radius: 4px;
  }

  .submit-arrow svg {
    width: 15px;
    height: 15px;
    overflow: visible;
  }

  .submit-arrow .groove {
    stroke: #52525b;
    stroke-width: 1.5;
    stroke-linecap: round;
    stroke-linejoin: round;
    filter: drop-shadow(0 -1px 0 rgba(0, 0, 0, 0.95))
      drop-shadow(0 0.75px 0 rgba(255, 255, 255, 0.2));
    transition: stroke 180ms ease, opacity 180ms ease, filter 180ms ease;
  }

  .submit-arrow .leds {
    stroke: #f4f4f5;
    stroke-width: 1.65;
    stroke-linecap: round;
    stroke-linejoin: round;
    opacity: 0;
    transition: opacity 180ms ease, filter 180ms ease;
  }

  .submit-arrow .leds-shaft {
    /* L = 9.5 -> 5 symmetric LED dots at 0..9.44 */
    stroke-dasharray: 0.01 2.35;
  }

  .submit-arrow .leds-head {
    /* L = 8*sqrt(2) ~= 11.314 -> 5 symmetric LED dots including both wing tips and apex */
    stroke-dasharray: 0.01 2.81;
  }

  .submit-arrow:is(:hover, :focus-visible) .groove {
    stroke: #a1a1aa;
    opacity: 0.45;
    filter: drop-shadow(0 0 3px rgba(212, 212, 216, 0.4));
  }

  .submit-arrow:is(:hover, :focus-visible) .leds {
    opacity: 1;
    filter: drop-shadow(0 0 2px rgba(244, 244, 245, 0.95))
      drop-shadow(0 0 7px rgba(212, 212, 216, 0.65));
  }

  .stop-btn svg {
    width: 14px;
    height: 14px;
    overflow: visible;
  }

  .stop-groove {
    stroke: #f87171;
    stroke-width: 1.4;
    fill: rgba(248, 113, 113, 0.16);
    opacity: 0.8;
    transition: opacity 160ms ease, filter 160ms ease;
  }

  .stop-leds {
    stroke: #fca5a5;
    stroke-width: 1.5;
    fill: rgba(248, 113, 113, 0.35);
    opacity: 0;
    transition: opacity 160ms ease, filter 160ms ease;
  }

  .stop-btn:is(:hover, :focus-visible) .stop-leds {
    opacity: 1;
    filter: drop-shadow(0 0 4px rgba(248, 113, 113, 0.9))
      drop-shadow(0 0 9px rgba(239, 68, 68, 0.5));
  }
</style>

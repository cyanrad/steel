<script lang="ts">
  import IconButton from './IconButton.svelte';
  import { onMount, untrack } from 'svelte';
  import {
    DeleteTicket,
    ListProjectTickets,
    UpdateTicket,
  } from '../bindings/steel/internal/store/store.js';
  import { TicketStatus, type Project, type Ticket } from '../bindings/steel/internal/store/models.js';
  import { STATUS_COLUMNS, importanceMeta, urgencyMeta } from './taskMeta.js';
  import { formatTimeSince } from './taskTime.js';
  import { sortColumnTickets } from './taskSort.js';
  import ProjectSelector from './ProjectSelector.svelte';
  import TaskModal from './TaskModal.svelte';
  import { clearOnEscape } from './searchInput.js';

  let {
    projects,
    selectedProjectId,
    ticketsRevision = 0,
    onSelectProject,
    onAddProject,
    onOpenTicketChat,
  }: {
    projects: Project[];
    selectedProjectId: string | null;
    ticketsRevision?: number;
    onSelectProject: (project: Project) => void;
    onAddProject: () => void;
    onOpenTicketChat?: (ticket: Ticket) => void;
  } = $props();

  let nowMs = $state(Date.now());

  onMount(() => {
    const timer = setInterval(() => {
      nowMs = Date.now();
    }, 60_000);
    return () => clearInterval(timer);
  });

  let tickets = $state<Ticket[]>([]);
  let loading = $state(false);
  let loadError = $state('');
  let draggedId = $state<string | null>(null);
  let dropColumn = $state<TicketStatus | null>(null);
  let deletingId = $state<string | null>(null);

  let modalOpen = $state(false);
  let titleSearchInputEl: HTMLInputElement | undefined = $state();
  let editingTicket = $state<Ticket | null>(null);
  let modalStatus = $state<TicketStatus>(TicketStatus.StatusTodo);
  let titleQuery = $state('');

  // The board shows exactly one project at a time: the app-wide active project.
  const activeProject = $derived(
    projects.find((p) => p.id === selectedProjectId) ?? projects[0] ?? null,
  );
  const activeProjectId = $derived(activeProject?.id ?? null);
  const filteredTickets = $derived.by(() => {
    const q = titleQuery.trim().toLowerCase();
    return q ? tickets.filter((t) => t.title.toLowerCase().includes(q)) : tickets;
  });

  const modalProjectId = $derived(editingTicket?.projectId ?? activeProjectId);

  $effect(() => {
    const projectId = activeProjectId;
    if (!projectId) {
      tickets = [];
      return;
    }

    let cancelled = false;
    loading = true;
    loadError = '';
    ListProjectTickets(projectId)
      .then((list) => {
        if (!cancelled) tickets = list ?? [];
      })
      .catch((err) => {
        if (!cancelled) loadError = err instanceof Error ? err.message : String(err);
      })
      .finally(() => {
        if (!cancelled) loading = false;
      });

    return () => {
      cancelled = true;
    };
  });

  // Silently refresh board tickets when approvals or MCP tools mutate tickets externally.
  let seenTicketsRevision = 0;
  $effect(() => {
    const rev = ticketsRevision;
    if (rev === seenTicketsRevision) return;
    seenTicketsRevision = rev;
    const projectId = untrack(() => activeProjectId);
    if (!projectId) return;
    let cancelled = false;
    ListProjectTickets(projectId)
      .then((list) => {
        if (!cancelled) tickets = list ?? [];
      })
      .catch(console.error);
    return () => {
      cancelled = true;
    };
  });

  const ticketsByStatus = (status: TicketStatus): Ticket[] =>
    sortColumnTickets(
      filteredTickets.filter((t) => t.status === status),
      status,
    );

  const openCreate = (status: TicketStatus): void => {
    editingTicket = null;
    modalStatus = status;
    modalOpen = true;
  };

  const openEdit = (ticket: Ticket): void => {
    editingTicket = ticket;
    modalStatus = ticket.status;
    modalOpen = true;
  };

  const handleKeydown = (e: KeyboardEvent): void => {
    if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'f') {
      if (projects.length === 0 || modalOpen) return;
      e.preventDefault();
      titleSearchInputEl?.focus();
      titleSearchInputEl?.select();
      return;
    }
    if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'n') {
      if (projects.length === 0 || modalOpen) return;
      e.preventDefault();
      openCreate(TicketStatus.StatusTodo);
    }
  };

  const handleSaved = (saved: Ticket): void => {
    const exists = tickets.some((t) => t.id === saved.id);
    tickets = saved.projectId !== activeProjectId
      ? tickets.filter((t) => t.id !== saved.id)
      : exists
      ? tickets.map((t) => (t.id === saved.id ? saved : t))
      : [...tickets, saved];
    modalOpen = false;
    editingTicket = null;
  };

  const deleteCard = async (e: MouseEvent, ticket: Ticket): Promise<void> => {
    e.stopPropagation();
    if (deletingId === ticket.id) return;
    deletingId = ticket.id;
    const previous = tickets;
    tickets = tickets.filter((t) => t.id !== ticket.id);
    if (editingTicket?.id === ticket.id) {
      modalOpen = false;
      editingTicket = null;
    }
    try {
      await DeleteTicket(ticket.id);
    } catch (err) {
      tickets = previous;
      loadError = err instanceof Error ? err.message : String(err);
    } finally {
      if (deletingId === ticket.id) deletingId = null;
    }
  };

  const handleDragStart = (e: DragEvent, ticket: Ticket): void => {
    draggedId = ticket.id;
    e.dataTransfer?.setData('text/plain', ticket.id);
    if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move';
  };

  const handleDragEnd = (): void => {
    draggedId = null;
    dropColumn = null;
  };

  const handleDrop = async (e: DragEvent, targetStatus: TicketStatus): Promise<void> => {
    e.preventDefault();
    const id = draggedId ?? e.dataTransfer?.getData('text/plain') ?? null;
    draggedId = null;
    dropColumn = null;
    if (!id) return;

    const current = tickets.find((t) => t.id === id);
    if (!current || current.status === targetStatus) return;

    // Optimistically move card so column drag feels instant; rollback if persistence fails.
    const previous = tickets;
    const optimisticClosedAt =
      targetStatus === TicketStatus.StatusDone || targetStatus === TicketStatus.StatusCancelled
        ? new Date().toISOString()
        : '';
    tickets = tickets.map((t) =>
      t.id === id ? { ...t, status: targetStatus, closedAt: optimisticClosedAt } : t,
    );
    try {
      const updated = await UpdateTicket(current.id, {
        parentId: current.parentId,
        title: current.title,
        status: targetStatus,
        importance: current.importance,
        urgency: current.urgency,
        description: current.description,
        documentation: current.documentation,
        context: current.context,
      });
      tickets = tickets.map((t) => (t.id === updated.id ? updated : t));
    } catch (err) {
      tickets = previous;
      loadError = err instanceof Error ? err.message : String(err);
    }
  };
</script>

<svelte:window onkeydown={handleKeydown} />

<main class="tasks-view">
  {#if projects.length === 0}
    <div class="no-project">
      <p>NO PROJECTS YET</p>
      <IconButton icon="add" label="Add project" onclick={onAddProject} />
    </div>
  {:else}
    <div class="tasks-header">
      <ProjectSelector
        {projects}
        {selectedProjectId}
        open={true}
        inline
        horizontal
        onSelect={onSelectProject}
      />

      <div class="header-right">
        {#if loadError}
          <span class="error-inline" role="alert">{loadError}</span>
        {/if}
        {#if titleQuery.trim()}
          <span class="match-count">[ {filteredTickets.length} / {tickets.length} ]</span>
        {/if}
        <div class="title-search">
          <svg class="search-icon" viewBox="0 0 14 14" fill="none" aria-hidden="true">
            <circle cx="6.25" cy="6.25" r="4.25" stroke="currentColor" stroke-width="1.35" />
            <line x1="9.4" y1="9.4" x2="12.5" y2="12.5" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" />
          </svg>
          <input
            bind:this={titleSearchInputEl}
            bind:value={titleQuery}
            type="text"
            class="title-input"
            placeholder="Filter title..."
            aria-label="Filter by title"
            use:clearOnEscape
          />
          {#if titleQuery}
            <button
              type="button"
              class="title-clear"
              aria-label="Clear title filter"
              onclick={() => (titleQuery = '')}
            >
              ×
            </button>
          {/if}
        </div>
      </div>
    </div>

    <div class="board" class:loading>
      {#each STATUS_COLUMNS as col (col.value)}
        {@const colTickets = ticketsByStatus(col.value)}
        <section
          class="column"
          class:drop-active={dropColumn === col.value}
          style="--col-color: {col.color}; --col-glow: {col.glow}"
          aria-label={col.label}
          ondragover={(e) => {
            e.preventDefault();
            dropColumn = col.value;
          }}
          ondragleave={(e) => {
            if (e.currentTarget === e.target) dropColumn = null;
          }}
          ondrop={(e) => handleDrop(e, col.value)}
        >
          <header class="col-header">
            <div class="col-left">
              <h2 class="col-title">{col.label}</h2>
              <span class="col-dot" aria-hidden="true"></span>
            </div>

            <div class="col-right">
              <span class="col-count">[ {colTickets.length} ]</span>
              <button
                type="button"
                class="col-add"
                aria-label={`Add task to ${col.label}`}
                onclick={() => openCreate(col.value)}
              >
                +
              </button>
            </div>
          </header>

          <div class="col-cards">
            {#each colTickets as ticket (ticket.id)}
              {@const imp = importanceMeta(ticket.importance)}
              {@const urg = urgencyMeta(ticket.urgency)}
              {@const age = formatTimeSince(ticket.createdAt, nowMs)}
              <div
                class="task-card"
                class:dragging={draggedId === ticket.id}
                role="button"
                tabindex="0"
                draggable="true"
                ondragstart={(e) => handleDragStart(e, ticket)}
                ondragend={handleDragEnd}
                onclick={() => openEdit(ticket)}
                onkeydown={(e) => {
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault();
                    openEdit(ticket);
                  }
                }}
              >
                <div class="task-head">
                  <button
                    type="button"
                    class="card-chat-btn"
                    aria-label={`Open chat with ${ticket.title}`}
                    title="Open in chat"
                    onclick={(e) => {
                      e.stopPropagation();
                      onOpenTicketChat?.(ticket);
                    }}
                  >
                    <svg viewBox="0 0 12 12" fill="none" aria-hidden="true">
                      <line x1="2.5" y1="9.5" x2="9.5" y2="2.5" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" />
                      <path d="M4.5 2.5H9.5V7.5" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round" />
                    </svg>
                  </button>

                  <span class="task-title">{ticket.title}</span>
                </div>

                <div class="task-footer">
                  <div class="priority-dots">
                    <span
                      class="priority-dot"
                      style="--dot-color: {imp.color}; --dot-glow: {imp.glow}"
                      title={`Importance: ${imp.label}`}
                      aria-label={`Importance: ${imp.label}`}
                    ></span>
                    <span
                      class="priority-dot"
                      style="--dot-color: {urg.color}; --dot-glow: {urg.glow}"
                      title={`Urgency: ${urg.label}`}
                      aria-label={`Urgency: ${urg.label}`}
                    ></span>
                  </div>

                  <div class="task-footer-right">
                    {#if age}
                      <span class="task-age">{age}</span>
                    {/if}
                    <button
                      type="button"
                      class="card-delete-circle"
                      aria-label={`Delete ${ticket.title}`}
                      title="Delete task"
                      disabled={deletingId === ticket.id}
                      onclick={(e) => void deleteCard(e, ticket)}
                    ></button>
                  </div>
                </div>
              </div>
            {/each}
          </div>
        </section>
      {/each}
    </div>
  {/if}
</main>

{#if modalOpen && modalProjectId}
  <TaskModal
    projectId={modalProjectId}
    {projects}
    ticket={editingTicket}
    initialStatus={modalStatus}
    onSaved={handleSaved}
    onCancel={() => {
      modalOpen = false;
      editingTicket = null;
    }}
  />
{/if}

<style>
  .tasks-view {
    flex: 1 1 auto;
    min-height: 0;
    display: flex;
    flex-direction: column;
    padding: 12px 20px 20px;
    gap: 14px;
  }

  .no-project {
    flex: 1 1 auto;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 14px;
    color: #52525b;
    font-size: 12px;
    letter-spacing: 0.14em;
  }

  .error-inline {
    font-size: 12px;
    color: #f87171;
  }

  .tasks-header {
    flex: 0 0 auto;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    flex-wrap: wrap;
  }

  .header-right {
    display: flex;
    align-items: center;
    gap: 10px;
    min-width: 0;
  }

  .title-search {
    position: relative;
    display: inline-flex;
    align-items: center;
    width: 220px;
    height: 28px;
    padding: 0 8px;
    border-radius: 7px;
    background: #101013;
    border: 1px solid rgba(255, 255, 255, 0.08);
    box-shadow: inset 0 1px 3px rgba(0, 0, 0, 0.55);
    gap: 6px;
    transition: border-color 150ms ease;
  }

  .title-search:focus-within {
    border-color: rgba(255, 255, 255, 0.22);
  }

  .search-icon {
    width: 12px;
    height: 12px;
    flex: 0 0 auto;
    color: #52525b;
  }

  .title-input {
    flex: 1 1 auto;
    min-width: 0;
    border: none;
    background: transparent;
    color: #e4e4e7;
    font-size: 11.5px;
    outline: none;
  }

  .title-input::placeholder {
    color: #52525b;
  }

  .title-clear {
    flex: 0 0 auto;
    width: 16px;
    height: 16px;
    padding: 0;
    border: none;
    background: transparent;
    color: #71717a;
    font-size: 13px;
    line-height: 1;
    cursor: pointer;
    display: inline-flex;
    align-items: center;
    justify-content: center;
  }

  .title-clear:hover {
    color: #f4f4f5;
  }

  .match-count {
    font-size: 10px;
    letter-spacing: 0.08em;
    font-variant-numeric: tabular-nums;
    color: #71717a;
    white-space: nowrap;
  }

  .board {
    flex: 1 1 auto;
    min-height: 0;
    display: grid;
    grid-template-columns: repeat(4, minmax(220px, 1fr));
    gap: 14px;
    overflow-x: auto;
    padding-bottom: 4px;
    transition: opacity 160ms ease;
  }

  .board.loading {
    opacity: 0.6;
  }

  /* Carved recessed column kept consistent with Steel's etched metal blocks. */
  .column {
    min-height: 0;
    display: flex;
    flex-direction: column;
    border-radius: 14px;
    background: #141417;
    border: 1px solid #09090b;
    box-shadow:
      inset 0 2px 5px rgba(0, 0, 0, 0.55),
      0 1px 0 rgba(255, 255, 255, 0.08);
    overflow: hidden;
    transition: border-color 160ms ease;
  }

  .column.drop-active {
    border-color: var(--col-color);
  }

  /* Nothing-inspired column header with dot-matrix index, faint perforated micro-grid, and [ count ]. */
  .col-header {
    flex: 0 0 auto;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 14px 13px 13px;
    border-bottom: 1px solid rgba(255, 255, 255, 0.07);
    background-image: radial-gradient(circle 0.75px at 50% 50%, rgba(255, 255, 255, 0.09) 100%, transparent 100%);
    background-size: 7px 7px;
    user-select: none;
  }

  .col-left {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
  }

  .col-title {
    margin: 0;
    font-size: 11px;
    font-weight: 500;
    letter-spacing: 0.13em;
    text-transform: uppercase;
    color: #d4d4d8;
    white-space: nowrap;
  }

  .col-dot {
    width: 6px;
    height: 6px;
    flex: 0 0 auto;
    border-radius: 50%;
    background: var(--col-color);
    box-shadow: 0 0 6px var(--col-glow);
  }

  .col-right {
    display: flex;
    align-items: center;
    gap: 6px;
    flex: 0 0 auto;
  }

  .col-count {
    font-size: 10.5px;
    letter-spacing: 0.08em;
    font-variant-numeric: tabular-nums;
    color: #71717a;
    white-space: nowrap;
  }

  .col-add {
    width: 20px;
    height: 20px;
    padding: 0;
    border: none;
    border-radius: 5px;
    background: transparent;
    color: #52525b;
    font-size: 15px;
    line-height: 1;
    cursor: pointer;
    transition: color 150ms ease;
  }

  .col-add:hover {
    color: #f4f4f5;
  }

  .col-cards {
    flex: 1 1 auto;
    min-height: 0;
    overflow-y: auto;
    padding: 12px;
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .task-card {
    width: 100%;
    padding: 13px 14px;
    border-radius: 10px;
    background: #18181b;
    border: 1px solid rgba(255, 255, 255, 0.08);
    box-shadow: 0 2px 6px rgba(0, 0, 0, 0.32);
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 8px;
    text-align: left;
    cursor: grab;
    transition: border-color 160ms ease, opacity 150ms ease;
  }

  .task-card:hover {
    border-color: rgba(255, 255, 255, 0.2);
  }

  .task-head {
    width: 100%;
    display: flow-root;
  }

  /* Float keeps the arrow strictly in the top-right corner so wrapped title lines use full width below it. */
  .card-chat-btn {
    float: right;
    width: 18px;
    height: 18px;
    margin: -1px -4px 0 4px;
    padding: 0;
    border: none;
    border-radius: 5px;
    background: transparent;
    color: #52525b;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    cursor: pointer;
    opacity: 0;
    pointer-events: none;
    transition: opacity 140ms ease, color 140ms ease, filter 140ms ease;
  }

  .card-chat-btn svg {
    width: 11px;
    height: 11px;
  }

  .task-card:is(:hover, :focus-within) .card-chat-btn {
    opacity: 1;
    pointer-events: auto;
  }

  .card-chat-btn:is(:hover, :focus-visible) {
    color: #f4f4f5;
    filter: drop-shadow(0 0 4px rgba(244, 244, 245, 0.7));
    outline: none;
  }

  .task-card.dragging {
    opacity: 0.4;
    cursor: grabbing;
  }

  .task-title {
    display: block;
    font-size: 13.5px;
    font-weight: 500;
    line-height: 1.35;
    color: #f4f4f5;
    letter-spacing: -0.01em;
    overflow-wrap: anywhere;
  }

  .task-footer {
    width: 100%;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding-top: 2px;
  }

  .priority-dots {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    flex: 0 0 auto;
  }

  .priority-dot {
    width: 6px;
    height: 6px;
    flex: 0 0 auto;
    border-radius: 50%;
    background: var(--dot-color);
    box-shadow: 0 0 5px var(--dot-glow);
  }

  /* Bottom-right proximity zone: covers the card's bottom-right corner padding so approaching
     the corner reveals the delete circle without triggering on general card hover. */
  .task-footer-right {
    position: relative;
    display: inline-flex;
    align-items: center;
    justify-content: flex-end;
    min-height: 14px;
    margin: -13px -14px -13px 0;
    padding: 13px 14px 13px 18px;
  }

  .task-age {
    font-size: 10.5px;
    font-weight: 400;
    letter-spacing: 0.02em;
    font-variant-numeric: tabular-nums;
    color: #6b6b76;
    white-space: nowrap;
    transition: transform 150ms ease;
  }

  .task-footer-right:is(:hover, :focus-within) .task-age {
    transform: translateX(-20px);
  }

  /* Bottom-right proximity hollow ruby ring circle, visually distinct from solid flat priority dots. */
  .card-delete-circle {
    position: absolute;
    right: 14px;
    top: 50%;
    transform: translateY(-50%) scale(0.86);
    width: 13px;
    height: 13px;
    padding: 0;
    border-radius: 50%;
    border: 1.75px solid #dc2626;
    background: radial-gradient(circle at 50% 50%, rgba(127, 29, 29, 0.35) 0%, rgba(24, 24, 27, 0.92) 70%);
    box-shadow:
      inset 0 0 2px rgba(0, 0, 0, 0.85),
      0 0 0 1px rgba(0, 0, 0, 0.7);
    cursor: pointer;
    opacity: 0;
    pointer-events: none;
    transition:
      opacity 140ms ease,
      transform 140ms ease,
      border-color 140ms ease,
      background 140ms ease,
      box-shadow 140ms ease;
  }

  /* Generous invisible hit area so the small circle is easy to click once revealed. */
  .card-delete-circle::after {
    content: '';
    position: absolute;
    inset: -5px;
  }

  .task-footer-right:is(:hover, :focus-within) .card-delete-circle {
    opacity: 1;
    pointer-events: auto;
    transform: translateY(-50%) scale(1);
  }

  .card-delete-circle:is(:hover, :focus-visible):not(:disabled) {
    border-color: #ef4444;
    background: radial-gradient(circle at 50% 50%, rgba(239, 68, 68, 0.45) 0%, rgba(153, 27, 27, 0.72) 72%);
    box-shadow:
      0 0 0 1px rgba(0, 0, 0, 0.8),
      0 0 7px rgba(239, 68, 68, 0.8),
      0 0 14px rgba(220, 38, 38, 0.4);
    outline: none;
  }

  .card-delete-circle:active:not(:disabled) {
    transform: translateY(-50%) scale(0.9);
  }

  .card-delete-circle:disabled {
    opacity: 0.4;
    cursor: default;
  }

  .board::-webkit-scrollbar,
  .col-cards::-webkit-scrollbar {
    width: 6px;
    height: 6px;
  }

  .board::-webkit-scrollbar-track,
  .col-cards::-webkit-scrollbar-track {
    background: transparent;
  }

  .board::-webkit-scrollbar-thumb,
  .col-cards::-webkit-scrollbar-thumb {
    background: #27272a;
    border-radius: 3px;
  }
</style>

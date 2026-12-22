<script lang="ts">
  import { onMount } from 'svelte';
  import {
    CreateTicket,
    MoveTicket,
    UpdateTicket,
  } from '../bindings/steel/internal/store/store.js';
  import {
    TicketStatus,
    TicketImportance,
    TicketUrgency,
    type ChatAttachment,
    type Project,
    type Ticket,
  } from '../bindings/steel/internal/store/models.js';
  import {
    STATUS_COLUMNS,
    IMPORTANCE_OPTIONS,
    URGENCY_OPTIONS,
  } from './taskMeta.js';
  import { isImageFile, saveAttachmentFile } from './attachmentFiles.js';
  import IconButton from './IconButton.svelte';
  import ImageLightbox from './ImageLightbox.svelte';
  import ProjectSelector from './ProjectSelector.svelte';

  let {
    projectId,
    projects = [],
    ticket = null,
    initialStatus = TicketStatus.StatusTodo,
    onSaved,
    onCancel,
  }: {
    projectId: string;
    projects?: Project[];
    ticket?: Ticket | null;
    initialStatus?: TicketStatus;
    onSaved: (saved: Ticket) => void;
    onCancel: () => void;
  } = $props();

  let title = $state('');
  // Existing top-level tasks can move to another project; the move is applied on save.
  let targetProjectId = $state('');
  const canMove = $derived(!!ticket && !ticket.parentId && projects.length > 1);
  const moving = $derived(!!ticket && targetProjectId !== ticket.projectId);
  let status = $state<TicketStatus>(TicketStatus.StatusTodo);
  let importance = $state<TicketImportance>(TicketImportance.ImportanceValuable);
  let urgency = $state<TicketUrgency>(TicketUrgency.UrgencyLater);
  let description = $state('');
  type DraftImage = { file: File; url: string; name: string; saved?: { projectId: string; image: ChatAttachment } };
  let images = $state<(ChatAttachment | DraftImage)[]>([]);
  let imagesChanged = $state(false);
  let preview = $state<ChatAttachment | DraftImage | null>(null);
  let picker: HTMLInputElement;
  let dragging = $state(false);

  let saving = $state(false);
  let error = $state('');
  let titleInput: HTMLInputElement | undefined = $state();
  let backdropPointerDown = false;

  // Gray options brighten to crisp white-grey when selected so they stand out cleanly from etched idle text.
  const activeTextColor = (color: string): string =>
    color === '#71717a' || color === '#52525b' || color === '#a1a1aa' ? '#e4e4e7' : color;

  $effect(() => {
    title = ticket?.title ?? '';
    targetProjectId = ticket?.projectId ?? projectId;
    status = ticket?.status ?? initialStatus;
    importance = ticket?.importance ?? TicketImportance.ImportanceValuable;
    urgency = ticket?.urgency ?? TicketUrgency.UrgencyLater;
    description = ticket?.description ?? '';
    images = [...(ticket?.images ?? [])];
    imagesChanged = false;
    preview = null;
    error = '';
    return () => {
      for (const image of images) {
        if ('file' in image) URL.revokeObjectURL(image.url);
      }
    };
  });

  onMount(() => {
    titleInput?.focus();
  });

  function addImages(files: FileList) {
    if (saving) return;
    error = '';
    for (const file of files) {
      if (!isImageFile(file) || !file.size || file.size > 20 * 1024 * 1024) {
        error = `Cannot attach ${file.name}. Choose an image up to 20 MB.`;
        continue;
      }
      images.push({ file, url: URL.createObjectURL(file), name: file.name || 'image.png' });
      imagesChanged = true;
    }
  }

  function removeImage(index: number) {
    const [image] = images.splice(index, 1);
    if ('file' in image) URL.revokeObjectURL(image.url);
    imagesChanged = true;
  }

  // Wait for the final project selection and reuse completed uploads if saving is retried.
  async function saveImages(projectId: string) {
    if (!imagesChanged) return undefined;
    const saved: ChatAttachment[] = [];
    for (const image of images) {
      if ('file' in image) {
        if (image.saved?.projectId !== projectId) {
          image.saved = { projectId, image: await saveAttachmentFile(projectId, image.file) };
        }
        saved.push(image.saved.image);
      } else {
        saved.push(image);
      }
    }
    return saved;
  }

  const save = async (): Promise<void> => {
    const trimmed = title.trim();
    if (!trimmed) {
      error = 'Task title is required';
      return;
    }
    if (saving) return;

    saving = true;
    error = '';
    try {
      const destination = ticket?.projectId ?? projectId;
      const fields = { title: trimmed, status, importance, urgency, description, images: await saveImages(destination) };
      let saved = ticket
        ? await UpdateTicket(ticket.id, {
            ...fields,
            parentId: ticket.parentId,
            documentation: ticket.documentation,
            context: ticket.context,
          })
        : await CreateTicket({
            ...fields,
            projectId: destination,
            parentId: null,
            documentation: '',
            context: '',
          });
      // Move after editing so new images are saved in the current project and then copied along.
      if (ticket && moving) saved = await MoveTicket(ticket.id, targetProjectId);
      onSaved(saved);
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
      saving = false;
    }
  };

  const submit = (e: SubmitEvent): void => {
    e.preventDefault();
    void save();
  };

  const handleKeydown = (e: KeyboardEvent): void => {
    // The project picker consumes its own Escape/Enter to close its search.
    if (e.defaultPrevented) return;
    if (e.key === 'Escape' && !saving) {
      onCancel();
      return;
    }
    if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
      e.preventDefault();
      void save();
    }
  };
</script>

<svelte:window onkeydown={handleKeydown} />

<div
  class="backdrop"
  role="presentation"
  onpointerdown={(e) => {
    backdropPointerDown = e.target === e.currentTarget;
  }}
  onclick={(e) => {
    const shouldClose = backdropPointerDown && e.target === e.currentTarget && !saving;
    backdropPointerDown = false;
    if (shouldClose) onCancel();
  }}
>
  <div class="modal" role="dialog" aria-modal="true" aria-labelledby="task-modal-title">
    <header class="modal-header">
      <div class="header-left">
        <span class="header-code" aria-hidden="true">
          {ticket ? `CV-${ticket.id.slice(0, 4).toUpperCase()} //` : 'TASK //'}
        </span>
        <p id="task-modal-title" class="modal-title">{ticket ? 'EDIT TASK' : 'NEW TASK'}</p>
      </div>

      <button
        type="submit"
        form="task-modal-form"
        class="save-hotkey"
        aria-label={ticket ? 'Save task (Ctrl+Enter)' : 'Create task (Ctrl+Enter)'}
        disabled={saving}
      >
        {saving ? '[SAVING...]' : '[CTRL + ENTER]'}
      </button>
    </header>

    <form id="task-modal-form" class="form" onsubmit={submit}>
      <input
        bind:this={titleInput}
        bind:value={title}
        type="text"
        class="etched"
        placeholder="Task title"
        aria-label="Task title"
        disabled={saving}
      />

      {#if canMove}
        <div class="project-row" class:disabled={saving}>
          <span class="col-label">PROJECT</span>
          <ProjectSelector
            {projects}
            selectedProjectId={targetProjectId}
            open
            inline
            horizontal
            onSelect={(project) => (targetProjectId = project.id)}
          />
          {#if moving}
            <span class="move-hint">MOVES ON SAVE</span>
          {/if}
        </div>
      {/if}

      <div class="columns">
        <div class="col" role="radiogroup" aria-label="Status">
          <span class="col-label">STATUS</span>
          <div class="col-list">
            {#each STATUS_COLUMNS as opt (opt.value)}
              <button
                type="button"
                role="radio"
                aria-checked={status === opt.value}
                class="etched-choice"
                class:selected={status === opt.value}
                style="--opt-color: {opt.color}; --opt-text: {activeTextColor(opt.color)}; --opt-glow: {opt.glow}"
                disabled={saving}
                onclick={() => (status = opt.value)}
              >
                <span class="socket-dot" aria-hidden="true"></span>
                <span>{opt.label}</span>
              </button>
            {/each}
          </div>
        </div>

        <div class="col col-divided" role="radiogroup" aria-label="Importance">
          <span class="col-label">IMPORTANCE</span>
          <div class="col-list">
            {#each IMPORTANCE_OPTIONS as opt (opt.value)}
              <button
                type="button"
                role="radio"
                aria-checked={importance === opt.value}
                class="etched-choice"
                class:selected={importance === opt.value}
                style="--opt-color: {opt.color}; --opt-text: {activeTextColor(opt.color)}; --opt-glow: {opt.glow}"
                disabled={saving}
                onclick={() => (importance = opt.value)}
              >
                <span class="socket-dot" aria-hidden="true"></span>
                <span>{opt.label}</span>
              </button>
            {/each}
          </div>
        </div>

        <div class="col col-divided" role="radiogroup" aria-label="Urgency">
          <span class="col-label">URGENCY</span>
          <div class="col-list">
            {#each URGENCY_OPTIONS as opt (opt.value)}
              <button
                type="button"
                role="radio"
                aria-checked={urgency === opt.value}
                class="etched-choice"
                class:selected={urgency === opt.value}
                style="--opt-color: {opt.color}; --opt-text: {activeTextColor(opt.color)}; --opt-glow: {opt.glow}"
                disabled={saving}
                onclick={() => (urgency = opt.value)}
              >
                <span class="socket-dot" aria-hidden="true"></span>
                <span>{opt.label}</span>
              </button>
            {/each}
          </div>
        </div>
      </div>

      <div
        class="etched description"
        class:dragging
        role="group"
        aria-label="Description and images"
        ondragover={(e) => {
          if (!e.dataTransfer?.types.includes('Files')) return;
          e.preventDefault();
          dragging = !saving;
        }}
        ondragleave={(e) => {
          if (!(e.relatedTarget instanceof Node && e.currentTarget.contains(e.relatedTarget))) dragging = false;
        }}
        ondrop={(e) => {
          dragging = false;
          if (!e.dataTransfer?.files.length) return;
          e.preventDefault();
          e.stopPropagation();
          addImages(e.dataTransfer.files);
        }}
      >
        <textarea
          class="area"
          rows={3}
          bind:value={description}
          placeholder="Description (optional) · Paste or drop images"
          aria-label="Task description"
          disabled={saving}
          onpaste={(e) => {
            if (!e.clipboardData?.files.length) return;
            e.preventDefault();
            e.stopPropagation();
            addImages(e.clipboardData.files);
          }}
        ></textarea>
        <input
          type="file"
          accept="image/png,image/jpeg,image/gif,image/webp,image/svg+xml,image/bmp"
          multiple hidden
          bind:this={picker}
          onchange={() => {
            if (picker.files) addImages(picker.files);
            picker.value = '';
          }}
        />
        <div class="attach">
          <IconButton icon="add" label="Attach images" compact led disabled={saving} onclick={() => picker.click()} />
        </div>
        {#if images.length}
          <div class="images">
            {#each images as image, i (image.url)}
              <div class="thumbnail">
                <button type="button" class="preview" aria-label={`Preview ${image.name}`} title={image.name}
                  onclick={() => (preview = image)}>
                  <img src={image.url} alt={image.name} draggable="false" />
                </button>
                <button type="button" class="remove" aria-label={`Remove ${image.name}`} title="Remove image"
                  disabled={saving} onclick={() => removeImage(i)}>×</button>
              </div>
            {/each}
          </div>
        {/if}
      </div>

      {#if error}
        <p class="error" role="alert">{error}</p>
      {/if}
    </form>
  </div>
</div>

{#if preview}
  <ImageLightbox attachment={preview} onClose={() => (preview = null)} />
{/if}

<style>
  .backdrop {
    position: fixed;
    inset: 0;
    z-index: 30;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 24px;
    background: rgba(9, 9, 11, 0.74);
    backdrop-filter: blur(4px);
  }

  .modal {
    width: min(480px, 100%);
    max-height: calc(100vh - 48px);
    display: flex;
    flex-direction: column;
    border-radius: 16px;
    background: var(--bg);
    border: 1px solid rgba(255, 255, 255, 0.08);
    box-shadow:
      0 24px 56px rgba(0, 0, 0, 0.7),
      inset 0 1px 0 rgba(255, 255, 255, 0.05);
    overflow: hidden;
  }

  /* Matching Nothing-style perforated dot header strip from the Kanban columns. */
  .modal-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 13px 20px;
    border-bottom: 1px solid rgba(255, 255, 255, 0.07);
    background-image: radial-gradient(circle 0.75px at 50% 50%, rgba(255, 255, 255, 0.09) 100%, transparent 100%);
    background-size: 7px 7px;
    user-select: none;
  }

  .header-left {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .save-hotkey {
    padding: 2px 4px;
    border: none;
    border-radius: 5px;
    background: transparent;
    color: #71717a;
    font-size: 10px;
    font-weight: 500;
    letter-spacing: 0.12em;
    cursor: pointer;
    transition: color 150ms ease, text-shadow 150ms ease, opacity 150ms ease;
  }

  .save-hotkey:is(:hover, :focus-visible):not(:disabled) {
    color: #f4f4f5;
    text-shadow:
      0 0 4px rgba(244, 244, 245, 0.7),
      0 0 10px rgba(244, 244, 245, 0.28);
    outline: none;
  }

  .save-hotkey:disabled {
    opacity: 0.45;
    cursor: default;
  }

  .header-code {
    font-size: 10.5px;
    letter-spacing: 0.12em;
    color: #52525b;
  }

  .modal-title {
    margin: 0;
    font-size: 11.5px;
    font-weight: 500;
    letter-spacing: 0.14em;
    color: #e4e4e7;
  }

  .form {
    padding: 18px 20px 20px;
    display: flex;
    flex-direction: column;
    gap: 18px;
    overflow-y: auto;
    min-height: 0;
  }

  .etched {
    width: 100%;
    padding: 11px 14px;
    border-radius: 10px;
    background: #141417;
    border: 1px solid #09090b;
    box-shadow:
      inset 0 2px 5px rgba(0, 0, 0, 0.55),
      0 1px 0 rgba(255, 255, 255, 0.09);
    color: #e4e4e7;
    caret-color: #e4e4e7;
    font-size: 14px;
    line-height: 1.5;
    outline: none;
  }

  .etched::placeholder, .area::placeholder {
    color: #71717a;
  }

  .description {
    position: relative;
    padding: 0;
    min-width: 0;
  }

  .description.dragging {
    border-color: #a1a1aa;
  }

  .area {
    display: block;
    width: 100%;
    padding: 11px 40px 11px 14px;
    border: none;
    outline: none;
    background: transparent;
    font: inherit;
    color: inherit;
    resize: vertical;
    min-height: 82px;
    max-height: 55vh;
  }

  .attach {
    position: absolute;
    top: 8px;
    right: 8px;
  }

  .images {
    display: flex;
    gap: 12px;
    overflow-x: auto;
    padding: 8px 14px 12px;
  }

  .thumbnail {
    position: relative;
    flex: none;
  }

  .preview, .preview img {
    display: block;
    width: 54px;
    height: 54px;
    object-fit: cover;
    border: none;
    border-radius: 6px;
    padding: 0;
    background: transparent;
    cursor: zoom-in;
  }

  .remove {
    position: absolute;
    right: -6px;
    top: -6px;
    width: 19px;
    height: 19px;
    padding: 0;
    border: 1px solid #52525b;
    border-radius: 50%;
    background: var(--bg);
    color: #e4e4e7;
    cursor: pointer;
  }

  .remove:is(:hover, :focus-visible) {
    color: #f87171;
    text-shadow: 0 0 6px currentColor;
  }

  /* Label stays on the first line while the picker's search suggestions wrap beside it. */
  .project-row {
    display: flex;
    align-items: baseline;
    gap: 14px;
    padding: 0 2px;
    min-height: 22px;
  }

  .project-row > :global(.selector-shell) {
    flex: 1 1 auto;
    min-width: 0;
    flex-wrap: wrap;
    row-gap: 8px;
  }

  .project-row.disabled {
    opacity: 0.45;
    pointer-events: none;
  }

  .move-hint {
    flex: none;
    font-size: 10px;
    font-weight: 500;
    letter-spacing: 0.14em;
    color: #fbbf24;
    text-shadow: 0 0 8px rgba(251, 191, 36, 0.35);
    user-select: none;
  }

  /* Three vertical columns for Status, Importance, and Urgency. */
  .columns {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    gap: 14px;
    padding: 4px 2px;
  }

  .col {
    display: flex;
    flex-direction: column;
    gap: 10px;
    min-width: 0;
  }

  .col-divided {
    padding-left: 14px;
    border-left: 1px solid rgba(255, 255, 255, 0.06);
  }

  .col-label {
    font-size: 10px;
    font-weight: 500;
    letter-spacing: 0.14em;
    color: #52525b;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.9),
      0 0.75px 0 rgba(255, 255, 255, 0.1);
    user-select: none;
  }

  .col-list {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 7px;
  }

  /* Plain text carved straight into the metal panel (no button boxes or pill borders). */
  .etched-choice {
    padding: 1px 0;
    border: none;
    background: transparent;
    display: inline-flex;
    align-items: center;
    gap: 8px;
    cursor: pointer;
    font-size: 12.5px;
    font-weight: 500;
    letter-spacing: 0.02em;
    color: #46464f;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.95),
      0 0.75px 0 rgba(255, 255, 255, 0.13);
    user-select: none;
    transition: color 160ms ease, text-shadow 160ms ease;
  }

  .etched-choice:focus-visible {
    outline: 1px solid rgba(255, 255, 255, 0.25);
    outline-offset: 3px;
    border-radius: 3px;
  }

  .socket-dot {
    width: 5px;
    height: 5px;
    flex: 0 0 auto;
    border-radius: 50%;
    background: #101013;
    box-shadow:
      inset 0 1px 1px rgba(0, 0, 0, 0.9),
      0 0.75px 0 rgba(255, 255, 255, 0.11);
    transition: background-color 160ms ease, box-shadow 160ms ease;
  }

  .etched-choice:hover:not(.selected) {
    color: #9f9fa9;
  }

  .etched-choice:hover:not(.selected) .socket-dot {
    background: var(--opt-color);
    box-shadow: 0 0 4px var(--opt-glow);
  }

  .etched-choice.selected {
    color: var(--opt-text);
    text-shadow: 0 0 8px var(--opt-glow);
  }

  .etched-choice.selected .socket-dot {
    background: var(--opt-color);
    box-shadow:
      0 0 4px var(--opt-glow),
      0 0 8px var(--opt-glow);
  }

  .error {
    margin: 0;
    padding-left: 2px;
    font-size: 12px;
    color: #f87171;
  }
</style>

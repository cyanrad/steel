<script lang="ts">
  import { tick } from 'svelte';
  import type { FileDiff } from '../bindings/steel/internal/git/models.js';
  import type { GitComment } from '../bindings/steel/internal/store/models.js';
  import IconButton from './IconButton.svelte';
  import { highlightHunkLines } from './codeHighlight.js';
  import { fileStatusMeta, formatCompactTime } from './gitMeta.js';
  import {
    anchorCommentsToFileDiff,
    collectSelectedRange,
    compactCommentSnippet,
    diffLineSideAndNumber,
    formatCommentAnchor,
    lineAnchorKey,
    sameCommentPath,
    type GitCommentDraft,
  } from './gitComments.js';
  import { renderMarkdown } from './markdown.js';

  type ActiveComposer =
    | { mode: 'file'; filePath: string }
    | {
        mode: 'line';
        filePath: string;
        hunkIndex: number;
        startIdx: number;
        endIdx: number;
        side: 'new' | 'old';
      };

  let {
    diffs = [],
    emptyMessage = 'No diff to display.',
    collapsible = true,
    comments = [],
    commentable = false,
    localOnlyNotice = false,
    focusedCommentId = null,
    onCreateComment,
    onUpdateComment,
    onResolveComment,
    onReopenComment,
    onDeleteComment,
  }: {
    diffs: FileDiff[];
    emptyMessage?: string;
    collapsible?: boolean;
    comments?: GitComment[];
    commentable?: boolean;
    localOnlyNotice?: boolean;
    focusedCommentId?: string | null;
    onCreateComment?: (draft: GitCommentDraft) => Promise<void> | void;
    onUpdateComment?: (id: string, body: string) => Promise<void> | void;
    onResolveComment?: (id: string) => Promise<void> | void;
    onReopenComment?: (id: string) => Promise<void> | void;
    onDeleteComment?: (id: string) => Promise<void> | void;
  } = $props();

  let rootEl = $state<HTMLDivElement | null>(null);
  let collapsed = $state<Record<string, boolean>>({});
  let activeComposer = $state<ActiveComposer | null>(null);
  let composerBody = $state('');
  let composerSaving = $state(false);
  let composerTextarea = $state<HTMLTextAreaElement | null>(null);

  let dragSelect = $state<{
    filePath: string;
    hunkIndex: number;
    startIdx: number;
    endIdx: number;
    side: 'new' | 'old';
  } | null>(null);

  let editingCommentId = $state<string | null>(null);
  let editBody = $state('');
  let editTextarea = $state<HTMLTextAreaElement | null>(null);
  let busyCommentIds = $state<Record<string, boolean>>({});
  let expandedResolved = $state<Record<string, boolean>>({});
  let highlightedCommentId = $state<string | null>(null);
  let highlightTimer: ReturnType<typeof setTimeout> | null = null;

  const highlightedHunksByFile = $derived(
    diffs.map((file) => {
      const path = file.path || file.oldPath || '';
      return (file.hunks ?? []).map((hunk) => highlightHunkLines(hunk.lines ?? [], path, file.oldPath || path));
    }),
  );

  const anchoredByFile = $derived(
    diffs.map((file) => anchorCommentsToFileDiff(file, comments)),
  );

  const activeRangeSelection = $derived.by(() => {
    const src = dragSelect
      ? dragSelect
      : activeComposer?.mode === 'line'
        ? activeComposer
        : null;
    if (!src) return null;
    const file = diffs.find((d) => sameCommentPath(d.path, src.filePath));
    const hunk = file?.hunks?.[src.hunkIndex];
    if (!hunk) return null;
    const range = collectSelectedRange(hunk, src.startIdx, src.endIdx, src.side);
    if (!range) return null;
    return {
      filePath: src.filePath,
      hunkIndex: src.hunkIndex,
      ...range,
    };
  });

  $effect(() => {
    if (activeComposer && composerTextarea) {
      composerTextarea.focus();
    }
  });

  $effect(() => {
    if (editingCommentId && editTextarea) {
      editTextarea.focus();
    }
  });

  $effect(() => {
    const targetId = focusedCommentId;
    if (!targetId) return;
    const target = comments.find((c) => c.id === targetId);
    if (!target) return;

    if (target.status === 'resolved' && !expandedResolved[target.id]) {
      expandedResolved = { ...expandedResolved, [target.id]: true };
    }
    const matchingFile = diffs.find(
      (f) => sameCommentPath(f.path, target.filePath) || (f.oldPath && sameCommentPath(f.oldPath, target.filePath)),
    );
    if (matchingFile && collapsed[matchingFile.path]) {
      collapsed = { ...collapsed, [matchingFile.path]: false };
    }

    highlightedCommentId = targetId;
    if (highlightTimer) clearTimeout(highlightTimer);
    highlightTimer = setTimeout(() => {
      if (highlightedCommentId === targetId) highlightedCommentId = null;
    }, 2200);

    void tick().then(() => {
      const el = rootEl?.querySelector<HTMLElement>(`[data-comment-id="${CSS.escape(targetId)}"]`);
      el?.scrollIntoView({ behavior: 'smooth', block: 'center' });
    });
  });

  const toggleFile = (path: string): void => {
    if (!collapsible) return;
    collapsed = { ...collapsed, [path]: !collapsed[path] };
  };

  const openFileComposer = (filePath: string): void => {
    if (!commentable) return;
    if (collapsed[filePath]) {
      collapsed = { ...collapsed, [filePath]: false };
    }
    if (activeComposer?.mode === 'file' && sameCommentPath(activeComposer.filePath, filePath)) {
      activeComposer = null;
      composerBody = '';
      return;
    }
    activeComposer = { mode: 'file', filePath };
    composerBody = '';
  };

  const handleLineButtonPointerDown = (
    e: PointerEvent,
    filePath: string,
    hunkIndex: number,
    lineIndex: number,
    side: 'new' | 'old',
  ): void => {
    if (!commentable || e.button !== 0) return;
    e.preventDefault();
    e.stopPropagation();

    // Shift+Click extends an open line composer in the same file & hunk into a range.
    if (
      e.shiftKey &&
      activeComposer?.mode === 'line' &&
      sameCommentPath(activeComposer.filePath, filePath) &&
      activeComposer.hunkIndex === hunkIndex
    ) {
      activeComposer = {
        ...activeComposer,
        endIdx: lineIndex,
      };
      return;
    }

    dragSelect = {
      filePath,
      hunkIndex,
      startIdx: lineIndex,
      endIdx: lineIndex,
      side,
    };

    const finishDrag = (): void => {
      window.removeEventListener('pointerup', finishDrag);
      window.removeEventListener('pointercancel', finishDrag);
      if (!dragSelect) return;
      const sel = dragSelect;
      dragSelect = null;
      activeComposer = {
        mode: 'line',
        filePath: sel.filePath,
        hunkIndex: sel.hunkIndex,
        startIdx: sel.startIdx,
        endIdx: sel.endIdx,
        side: sel.side,
      };
      composerBody = '';
    };

    window.addEventListener('pointerup', finishDrag);
    window.addEventListener('pointercancel', finishDrag);
  };

  const handleLineRowPointerEnter = (filePath: string, hunkIndex: number, lineIndex: number): void => {
    if (!dragSelect) return;
    if (!sameCommentPath(dragSelect.filePath, filePath) || dragSelect.hunkIndex !== hunkIndex) return;
    if (dragSelect.endIdx !== lineIndex) {
      dragSelect = { ...dragSelect, endIdx: lineIndex };
    }
  };

  const cancelComposer = (): void => {
    if (composerSaving) return;
    activeComposer = null;
    composerBody = '';
  };

  const submitComposer = async (): Promise<void> => {
    if (!activeComposer || !onCreateComment || composerSaving) return;
    const body = composerBody.trim();
    if (!body) return;

    let draft: GitCommentDraft;
    if (activeComposer.mode === 'file') {
      draft = {
        filePath: activeComposer.filePath,
        side: 'file',
        startLine: 0,
        endLine: 0,
        lineContent: '',
        body,
      };
    } else {
      const range = activeRangeSelection;
      if (!range) return;
      draft = {
        filePath: activeComposer.filePath,
        side: range.side,
        startLine: range.startLine,
        endLine: range.endLine,
        lineContent: range.lineContent,
        body,
      };
    }

    composerSaving = true;
    try {
      await onCreateComment(draft);
      activeComposer = null;
      composerBody = '';
    } finally {
      composerSaving = false;
    }
  };

  const setCommentBusy = (id: string, busy: boolean): void => {
    if (busy) {
      busyCommentIds = { ...busyCommentIds, [id]: true };
    } else {
      const next = { ...busyCommentIds };
      delete next[id];
      busyCommentIds = next;
    }
  };

  const startEdit = (c: GitComment): void => {
    editingCommentId = c.id;
    editBody = c.body;
    if (c.status === 'resolved') {
      expandedResolved = { ...expandedResolved, [c.id]: true };
    }
  };

  const cancelEdit = (): void => {
    editingCommentId = null;
    editBody = '';
  };

  const submitEdit = async (id: string): Promise<void> => {
    if (!onUpdateComment || busyCommentIds[id]) return;
    const next = editBody.trim();
    if (!next) return;
    setCommentBusy(id, true);
    try {
      await onUpdateComment(id, next);
      editingCommentId = null;
      editBody = '';
    } finally {
      setCommentBusy(id, false);
    }
  };

  const handleResolve = async (id: string): Promise<void> => {
    if (!onResolveComment || busyCommentIds[id]) return;
    setCommentBusy(id, true);
    try {
      await onResolveComment(id);
    } finally {
      setCommentBusy(id, false);
    }
  };

  const handleReopen = async (id: string): Promise<void> => {
    if (!onReopenComment || busyCommentIds[id]) return;
    setCommentBusy(id, true);
    try {
      await onReopenComment(id);
    } finally {
      setCommentBusy(id, false);
    }
  };

  const handleDelete = async (id: string): Promise<void> => {
    if (!onDeleteComment || busyCommentIds[id]) return;
    setCommentBusy(id, true);
    try {
      await onDeleteComment(id);
      if (editingCommentId === id) {
        editingCommentId = null;
        editBody = '';
      }
    } finally {
      setCommentBusy(id, false);
    }
  };

  const toggleResolvedExpanded = (id: string): void => {
    expandedResolved = { ...expandedResolved, [id]: !expandedResolved[id] };
  };
</script>

{#snippet composerCard(anchorLabel: string)}
  <div class="comment-composer">
    <div class="composer-head">
      <div class="composer-meta">
        <span class="c-dot open" aria-hidden="true"></span>
        <span class="anchor-tag">{anchorLabel}</span>
        <span class="agent-only-tag">
          {localOnlyNotice ? 'LOCAL AGENT COMMENT · NOT POSTED TO PR' : 'LOCAL AGENT COMMENT'}
        </span>
      </div>
      <span class="composer-hint">Ctrl+Enter to save</span>
    </div>
    <textarea
      bind:this={composerTextarea}
      class="composer-input"
      rows="3"
      placeholder="Leave instructions or review feedback for an agent..."
      bind:value={composerBody}
      disabled={composerSaving}
      onkeydown={(e) => {
        if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
          e.preventDefault();
          void submitComposer();
        } else if (e.key === 'Escape') {
          e.preventDefault();
          e.stopPropagation();
          cancelComposer();
        }
      }}
    ></textarea>
    <div class="composer-foot">
      <button type="button" class="c-btn ghost" disabled={composerSaving} onclick={cancelComposer}>
        CANCEL
      </button>
      <button
        type="button"
        class="c-btn primary"
        disabled={composerSaving || !composerBody.trim()}
        onclick={() => void submitComposer()}
      >
        {composerSaving ? 'SAVING...' : 'ADD COMMENT'}
      </button>
    </div>
  </div>
{/snippet}

{#snippet commentCard(c: GitComment, outdated: boolean)}
  {@const isResolved = c.status === 'resolved'}
  {@const isExpanded = !isResolved || Boolean(expandedResolved[c.id]) || editingCommentId === c.id}
  {@const isBusy = Boolean(busyCommentIds[c.id])}
  {@const anchorLabel = formatCommentAnchor(c)}
  <article
    class="comment-card"
    class:resolved={isResolved}
    class:compact={!isExpanded}
    class:focused={highlightedCommentId === c.id}
    data-comment-id={c.id}
  >
    {#if !isExpanded}
      <div class="resolved-summary">
        <button
          type="button"
          class="resolved-toggle"
          onclick={() => toggleResolvedExpanded(c.id)}
          title="Expand resolved comment"
        >
          <span class="c-dot resolved" aria-hidden="true"></span>
          <span class="status-pill resolved">RESOLVED</span>
          <span class="anchor-tag">{anchorLabel}</span>
          {#if outdated}
            <span class="outdated-tag">OUTDATED</span>
          {/if}
          <span class="resolved-preview">{compactCommentSnippet(c.body, 78)}</span>
          {#if c.resolutionNote}
            <span class="resolved-note-inline">
              · {c.resolvedBy === 'agent' ? 'Agent' : 'Resolved'}: {compactCommentSnippet(c.resolutionNote, 68)}
            </span>
          {/if}
        </button>
        {#if commentable}
          <div class="comment-actions">
            <IconButton
              compact
              icon="reset"
              label="Reopen comment"
              disabled={isBusy}
              onclick={() => void handleReopen(c.id)}
            />
            <IconButton
              compact
              danger
              icon="trash"
              label="Delete comment"
              disabled={isBusy}
              onclick={() => void handleDelete(c.id)}
            />
          </div>
        {/if}
      </div>
    {:else}
      <div class="comment-head">
        <div class="comment-head-left">
          <span class="c-dot" class:open={!isResolved} class:resolved={isResolved} aria-hidden="true"></span>
          <span class="status-pill" class:resolved={isResolved}>
            {isResolved ? 'RESOLVED' : 'OPEN'}
          </span>
          <span class="anchor-tag">{anchorLabel}</span>
          {#if outdated}
            <span class="outdated-tag">OUTDATED</span>
          {/if}
          {#if localOnlyNotice}
            <span class="agent-only-tag">AGENT ONLY</span>
          {/if}
          {#if c.createdAt}
            <span class="comment-time">{formatCompactTime(c.createdAt)}</span>
          {/if}
        </div>
        <div class="comment-actions">
          {#if isResolved}
            <button
              type="button"
              class="c-mini-btn"
              onclick={() => toggleResolvedExpanded(c.id)}
              title="Collapse resolved comment"
            >
              HIDE
            </button>
          {/if}
          {#if commentable}
            {#if isResolved}
              <IconButton
                compact
                icon="reset"
                label="Reopen comment"
                disabled={isBusy}
                onclick={() => void handleReopen(c.id)}
              />
            {:else}
              <IconButton
                compact
                icon="resolve"
                label="Resolve comment"
                disabled={isBusy}
                onclick={() => void handleResolve(c.id)}
              />
              <IconButton
                compact
                icon="edit"
                label="Edit comment"
                disabled={isBusy}
                onclick={() => startEdit(c)}
              />
            {/if}
            <IconButton
              compact
              danger
              icon="trash"
              label="Delete comment"
              disabled={isBusy}
              onclick={() => void handleDelete(c.id)}
            />
          {/if}
        </div>
      </div>

      {#if outdated && c.lineContent}
        <pre class="outdated-snippet">{c.lineContent}</pre>
      {/if}

      {#if editingCommentId === c.id}
        <div class="edit-wrap">
          <textarea
            bind:this={editTextarea}
            class="composer-input"
            rows="3"
            bind:value={editBody}
            disabled={isBusy}
            onkeydown={(e) => {
              if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
                e.preventDefault();
                void submitEdit(c.id);
              } else if (e.key === 'Escape') {
                e.preventDefault();
                e.stopPropagation();
                cancelEdit();
              }
            }}
          ></textarea>
          <div class="composer-foot">
            <button type="button" class="c-btn ghost" disabled={isBusy} onclick={cancelEdit}>
              CANCEL
            </button>
            <button
              type="button"
              class="c-btn primary"
              disabled={isBusy || !editBody.trim()}
              onclick={() => void submitEdit(c.id)}
            >
              {isBusy ? 'SAVING...' : 'SAVE'}
            </button>
          </div>
        </div>
      {:else}
        <div class="comment-body">{@html renderMarkdown(c.body)}</div>
      {/if}

      {#if isResolved && (c.resolutionNote || c.resolvedBy)}
        <div class="resolution-box">
          <div class="resolution-head">
            <span class="resolution-by">
              {c.resolvedBy === 'agent' ? 'RESOLVED BY AGENT' : 'RESOLVED'}
            </span>
            {#if c.resolvedAt}
              <span class="comment-time">{formatCompactTime(c.resolvedAt)}</span>
            {/if}
          </div>
          {#if c.resolutionNote}
            <div class="resolution-text">{@html renderMarkdown(c.resolutionNote)}</div>
          {/if}
        </div>
      {/if}
    {/if}
  </article>
{/snippet}

{#if diffs.length === 0}
  <div class="diff-empty">{emptyMessage}</div>
{:else}
  <div class="diff-list" bind:this={rootEl}>
    {#if commentable && localOnlyNotice}
      <div class="pr-local-banner">
        <span class="c-dot open" aria-hidden="true"></span>
        <span>Inline diff comments here are local-only for agents and are never posted to the GitHub PR.</span>
      </div>
    {/if}

    {#each diffs as file, idx (`${file.path}-${idx}`)}
      {@const meta = fileStatusMeta(file.status)}
      {@const isCollapsed = Boolean(collapsed[file.path])}
      {@const anchored = anchoredByFile[idx]}
      {@const showFileComposer =
        commentable && activeComposer?.mode === 'file' && sameCommentPath(activeComposer.filePath, file.path)}
      {@const colSpan = commentable ? 5 : 4}
      <section class="diff-file">
        <div class="diff-file-head" class:static={!collapsible}>
          {#if collapsible}
            <button
              type="button"
              class="head-toggle"
              aria-expanded={!isCollapsed}
              onclick={() => toggleFile(file.path)}
            >
              <svg class="chev" class:open={!isCollapsed} viewBox="0 0 12 12" fill="none" aria-hidden="true">
                <path d="M4.25 2.5L7.75 6L4.25 9.5" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round" />
              </svg>
              <span class="status-char" style="color: {meta.color}" title={meta.label}>{meta.short}</span>
              <span class="file-path">
                {#if file.oldPath && file.oldPath !== file.path && file.status === 'R'}
                  <span class="old-path">{file.oldPath}</span>
                  <span class="arrow">→</span>
                {/if}
                {file.path}
              </span>
            </button>
          {:else}
            <div class="head-toggle static">
              <span class="status-char" style="color: {meta.color}" title={meta.label}>{meta.short}</span>
              <span class="file-path">
                {#if file.oldPath && file.oldPath !== file.path && file.status === 'R'}
                  <span class="old-path">{file.oldPath}</span>
                  <span class="arrow">→</span>
                {/if}
                {file.path}
              </span>
            </div>
          {/if}

          <span class="head-right">
            {#if anchored.openCount > 0}
              <span class="file-comment-count" title={`${anchored.openCount} open agent comment${anchored.openCount === 1 ? '' : 's'}`}>
                <span class="c-dot open" aria-hidden="true"></span>
                <span>{anchored.openCount}</span>
              </span>
            {/if}
            {#if file.additions > 0}
              <span class="stat-add">+{file.additions}</span>
            {/if}
            {#if file.deletions > 0}
              <span class="stat-del">-{file.deletions}</span>
            {/if}
            {#if commentable}
              <IconButton
                compact
                icon="comment"
                label="Add file-level agent comment"
                aria-expanded={showFileComposer}
                onclick={() => openFileComposer(file.path)}
              />
            {/if}
          </span>
        </div>

        {#if !isCollapsed}
          {#if showFileComposer || anchored.fileLevel.length > 0 || anchored.outdated.length > 0}
            <div class="file-comments-band">
              {#each anchored.fileLevel as c (c.id)}
                {@render commentCard(c, false)}
              {/each}
              {#each anchored.outdated as c (c.id)}
                {@render commentCard(c, true)}
              {/each}
              {#if showFileComposer}
                {@render composerCard('FILE')}
              {/if}
            </div>
          {/if}

          {#if file.binary}
            <div class="diff-note">Binary file changed - inline diff unavailable.</div>
          {:else if (file.hunks?.length ?? 0) === 0}
            <div class="diff-note">No textual line changes in this file.</div>
          {:else}
            <div class="diff-body" class:dragging-range={dragSelect !== null}>
              <table class="diff-table">
                <tbody>
                  {#each file.hunks ?? [] as hunk, hIdx}
                    {@const htmlLines = highlightedHunksByFile[idx]?.[hIdx] ?? []}
                    <tr class="hunk-row">
                      {#if commentable}
                        <td class="gutter-act"></td>
                      {/if}
                      <td class="ln ln-old"></td>
                      <td class="ln ln-new"></td>
                      <td class="sign"></td>
                      <td class="code hunk-code">{hunk.header}</td>
                    </tr>
                    {#each hunk.lines as line, lIdx}
                      {@const target = diffLineSideAndNumber(line)}
                      {@const key = lineAnchorKey(hIdx, lIdx)}
                      {@const lineComments = anchored.byLineKey[key] ?? []}
                      {@const isSelected =
                        activeRangeSelection !== null &&
                        sameCommentPath(activeRangeSelection.filePath, file.path) &&
                        activeRangeSelection.hunkIndex === hIdx &&
                        activeRangeSelection.highlightedIndices.has(lIdx)}
                      {@const showLineComposer =
                        commentable &&
                        dragSelect === null &&
                        activeComposer?.mode === 'line' &&
                        activeRangeSelection !== null &&
                        sameCommentPath(activeRangeSelection.filePath, file.path) &&
                        activeRangeSelection.hunkIndex === hIdx &&
                        activeRangeSelection.anchorIdx === lIdx}
                      <tr
                        class="line-row kind-{line.kind}"
                        class:range-selected={isSelected}
                        class:has-comments={lineComments.length > 0}
                        onpointerenter={() => handleLineRowPointerEnter(file.path, hIdx, lIdx)}
                      >
                        {#if commentable}
                          <td class="gutter-act">
                            {#if target}
                              <button
                                type="button"
                                class="add-comment-btn"
                                title="Add agent comment (drag or Shift+click for range)"
                                aria-label={`Add comment on ${target.side === 'old' ? 'old ' : ''}line ${target.lineNumber}`}
                                onpointerdown={(e) =>
                                  handleLineButtonPointerDown(e, file.path, hIdx, lIdx, target.side)}
                                onkeydown={(e) => {
                                  if (e.key === 'Enter' || e.key === ' ') {
                                    e.preventDefault();
                                    activeComposer = {
                                      mode: 'line',
                                      filePath: file.path,
                                      hunkIndex: hIdx,
                                      startIdx: lIdx,
                                      endIdx: lIdx,
                                      side: target.side,
                                    };
                                    composerBody = '';
                                  }
                                }}
                              >
                                +
                              </button>
                            {/if}
                          </td>
                        {/if}
                        <td class="ln ln-old">{line.oldLine > 0 ? line.oldLine : ''}</td>
                        <td class="ln ln-new">{line.newLine > 0 ? line.newLine : ''}</td>
                        <td class="sign">
                          {line.kind === 'add' ? '+' : line.kind === 'del' ? '-' : ' '}
                        </td>
                        <td class="code"><pre class="hljs-code">{@html htmlLines[lIdx] ?? ''}</pre></td>
                      </tr>

                      {#if lineComments.length > 0 || showLineComposer}
                        <tr class="comment-row">
                          <td colspan={colSpan} class="comment-cell">
                            <div class="comment-thread">
                              {#each lineComments as c (c.id)}
                                {@render commentCard(c, false)}
                              {/each}
                              {#if showLineComposer && activeRangeSelection}
                                {@render composerCard(
                                  formatCommentAnchor({
                                    side: activeRangeSelection.side,
                                    startLine: activeRangeSelection.startLine,
                                    endLine: activeRangeSelection.endLine,
                                  }),
                                )}
                              {/if}
                            </div>
                          </td>
                        </tr>
                      {/if}
                    {/each}
                  {/each}
                </tbody>
              </table>
              {#if file.truncated}
                <div class="diff-note">Diff output truncated for performance.</div>
              {/if}
            </div>
          {/if}
        {/if}
      </section>
    {/each}
  </div>
{/if}

<style>
  .diff-empty {
    padding: 36px 20px;
    text-align: center;
    font-size: 12px;
    color: #52525b;
    letter-spacing: 0.02em;
    text-shadow:
      0 -1px 0 rgba(0, 0, 0, 0.95),
      0 0.75px 0 rgba(255, 255, 255, 0.12);
    user-select: none;
  }

  .diff-list {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .pr-local-banner {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 7px 12px;
    border-radius: 8px;
    background: #141417;
    border: 1px solid #09090b;
    box-shadow:
      inset 0 1px 4px rgba(0, 0, 0, 0.45),
      0 1px 0 rgba(255, 255, 255, 0.05);
    font-size: 11px;
    color: #a1a1aa;
  }

  /* Recessed carved-metal diff container with no inner borders. */
  .diff-file {
    background: #141417;
    border: 1px solid #09090b;
    border-radius: 10px;
    overflow: hidden;
    box-shadow:
      inset 0 2px 5px rgba(0, 0, 0, 0.45),
      0 1px 0 rgba(255, 255, 255, 0.06);
  }

  .diff-file-head {
    width: 100%;
    padding: 6px 10px 6px 12px;
    background: #141417;
    color: #a1a1aa;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
  }

  .head-toggle {
    flex: 1 1 auto;
    min-width: 0;
    padding: 2px 0;
    border: none;
    background: transparent;
    color: inherit;
    display: inline-flex;
    align-items: center;
    gap: 8px;
    cursor: pointer;
    text-align: left;
    transition: color 140ms ease;
  }

  .head-toggle.static {
    cursor: default;
  }

  .head-toggle:hover:not(.static) {
    color: #f4f4f5;
  }

  .head-toggle:focus-visible {
    outline: none;
  }

  .chev {
    width: 11px;
    height: 11px;
    flex: 0 0 auto;
    color: #52525b;
    transition: transform 140ms ease, color 140ms ease;
  }

  .head-toggle:hover:not(.static) .chev {
    color: #a1a1aa;
  }

  .chev.open {
    transform: rotate(90deg);
  }

  .status-char {
    width: 12px;
    text-align: center;
    flex: 0 0 auto;
    font-size: 10.5px;
    font-weight: 700;
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
  }

  .file-path {
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 12px;
    color: #d4d4d8;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    transition: color 140ms ease, text-shadow 140ms ease;
  }

  .head-toggle:hover:not(.static) .file-path {
    color: #f4f4f5;
    text-shadow:
      0 0 3px rgba(228, 228, 231, 0.25),
      0 0 7px rgba(161, 161, 170, 0.12);
  }

  .old-path {
    color: #52525b;
  }

  .arrow {
    color: #3f3f46;
    margin: 0 5px;
  }

  .head-right {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    flex: 0 0 auto;
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 11px;
    font-variant-numeric: tabular-nums;
  }

  .file-comment-count {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    padding: 1px 6px;
    border-radius: 999px;
    background: rgba(250, 204, 21, 0.1);
    color: #fde047;
    font-size: 10.5px;
    font-weight: 600;
  }

  .stat-add {
    color: #4ade80;
  }

  .stat-del {
    color: #f87171;
  }

  .diff-note {
    padding: 12px 14px;
    font-size: 11.5px;
    color: #52525b;
    background: #101013;
  }

  .file-comments-band {
    background: #101013;
    padding: 8px 12px;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .diff-body {
    overflow-x: auto;
    background: #101013;
    padding: 2px 0 4px;
  }

  .diff-body.dragging-range {
    user-select: none;
  }

  .diff-body::-webkit-scrollbar {
    height: 6px;
  }

  .diff-body::-webkit-scrollbar-track {
    background: transparent;
  }

  .diff-body::-webkit-scrollbar-thumb {
    background: #27272a;
    border-radius: 3px;
  }

  .diff-table {
    width: 100%;
    border-collapse: collapse;
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 12px;
    line-height: 1.55;
    font-variant-numeric: tabular-nums;
  }

  .hunk-row {
    background: rgba(255, 255, 255, 0.018);
  }

  .hunk-code {
    padding: 4px 10px 4px 4px;
    font-size: 10.5px;
    color: #52525b;
    white-space: pre;
    user-select: none;
  }

  .gutter-act {
    width: 24px;
    min-width: 24px;
    padding: 0 0 0 4px;
    text-align: center;
    vertical-align: top;
    user-select: none;
  }

  .add-comment-btn {
    width: 16px;
    height: 16px;
    margin-top: 1px;
    padding: 0;
    border: 1px solid #09090b;
    border-radius: 4px;
    background: #1c1c21;
    color: #f4f4f5;
    font-family: inherit;
    font-size: 12px;
    line-height: 1;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    cursor: pointer;
    opacity: 0;
    box-shadow:
      inset 0 1px 2px rgba(0, 0, 0, 0.5),
      0 1px 0 rgba(255, 255, 255, 0.08);
    transition: opacity 110ms ease, background-color 110ms ease, color 110ms ease, border-color 110ms ease;
  }

  .line-row:hover .add-comment-btn,
  .line-row.range-selected .add-comment-btn,
  .add-comment-btn:focus-visible {
    opacity: 1;
  }

  .add-comment-btn:hover {
    background: #27272e;
    border-color: rgba(250, 204, 21, 0.45);
    color: #fde047;
  }

  .add-comment-btn:focus-visible {
    outline: 1px solid #fde047;
    outline-offset: 1px;
  }

  .ln {
    width: 40px;
    min-width: 40px;
    padding: 0 8px 0 6px;
    text-align: right;
    color: #3f3f46;
    user-select: none;
    vertical-align: top;
  }

  .sign {
    width: 18px;
    min-width: 18px;
    text-align: center;
    user-select: none;
    color: #52525b;
    vertical-align: top;
  }

  .code {
    padding: 0 14px 0 4px;
    color: #c8c8d0;
    vertical-align: top;
  }

  .code pre {
    margin: 0;
    font: inherit;
    white-space: pre;
  }

  .line-row.kind-add {
    background: rgba(74, 222, 128, 0.08);
  }

  .line-row.kind-add .ln-old {
    box-shadow: inset 2px 0 0 rgba(74, 222, 128, 0.42);
  }

  .line-row.kind-add .ln {
    color: rgba(134, 239, 172, 0.48);
  }

  .line-row.kind-add .sign {
    color: #4ade80;
    font-weight: 600;
  }

  .line-row.kind-add .code {
    color: #e4e4e7;
  }

  .line-row.kind-del {
    background: rgba(248, 113, 113, 0.085);
  }

  .line-row.kind-del .ln-old {
    box-shadow: inset 2px 0 0 rgba(248, 113, 113, 0.45);
  }

  .line-row.kind-del .ln {
    color: rgba(252, 165, 165, 0.48);
  }

  .line-row.kind-del .sign {
    color: #f87171;
    font-weight: 600;
  }

  .line-row.kind-del .code {
    color: #e4e4e7;
  }

  .line-row.range-selected {
    background: rgba(250, 204, 21, 0.11);
  }

  .line-row.range-selected .ln-old {
    box-shadow: inset 2px 0 0 rgba(250, 204, 21, 0.72);
  }

  .line-row.kind-add .code :global(.hljs-comment),
  .line-row.kind-del .code :global(.hljs-comment) {
    color: #7c7c89;
  }

  .code :global(mark.diff-word-add) {
    background: rgba(74, 222, 128, 0.22);
    color: inherit;
    border-radius: 2px;
    padding: 0 1px;
  }

  .code :global(mark.diff-word-del) {
    background: rgba(248, 113, 113, 0.24);
    color: inherit;
    border-radius: 2px;
    padding: 0 1px;
  }

  .line-row.kind-meta {
    color: #52525b;
  }

  /* Inline PR-style agent comment threads */
  .comment-row {
    background: #101013;
  }

  .comment-cell {
    padding: 6px 14px 10px 44px;
    white-space: normal;
    font-family: 'Space Grotesk', system-ui, -apple-system, sans-serif;
    line-height: 1.45;
  }

  .comment-thread {
    display: flex;
    flex-direction: column;
    gap: 8px;
    max-width: 820px;
  }

  .comment-composer,
  .comment-card {
    background: #151519;
    border: 1px solid #09090b;
    border-left: 2px solid rgba(250, 204, 21, 0.62);
    border-radius: 8px;
    padding: 9px 11px;
    box-shadow:
      inset 0 1px 4px rgba(0, 0, 0, 0.42),
      0 1px 0 rgba(255, 255, 255, 0.05);
    transition: border-color 160ms ease, box-shadow 160ms ease;
  }

  .comment-card.resolved {
    border-left-color: rgba(74, 222, 128, 0.45);
    background: #131317;
  }

  .comment-card.compact {
    padding: 5px 8px 5px 10px;
  }

  .comment-card.focused {
    border-color: rgba(250, 204, 21, 0.5);
    box-shadow:
      0 0 0 1px rgba(250, 204, 21, 0.24),
      inset 0 1px 4px rgba(0, 0, 0, 0.42);
  }

  .composer-head,
  .comment-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    margin-bottom: 7px;
  }

  .composer-meta,
  .comment-head-left {
    display: inline-flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
    min-width: 0;
  }

  .c-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    flex: 0 0 auto;
  }

  .c-dot.open {
    background: #facc15;
    box-shadow: 0 0 6px rgba(250, 204, 21, 0.5);
  }

  .c-dot.resolved {
    background: #4ade80;
    box-shadow: 0 0 5px rgba(74, 222, 128, 0.4);
  }

  .status-pill {
    font-size: 9.5px;
    font-weight: 600;
    letter-spacing: 0.08em;
    color: #fde047;
  }

  .status-pill.resolved {
    color: #4ade80;
  }

  .anchor-tag {
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 10.5px;
    color: #d4d4d8;
    background: rgba(255, 255, 255, 0.05);
    padding: 1px 5px;
    border-radius: 4px;
    font-variant-numeric: tabular-nums;
  }

  .agent-only-tag {
    font-size: 9.5px;
    letter-spacing: 0.07em;
    color: #71717a;
  }

  .outdated-tag {
    font-size: 9.5px;
    font-weight: 600;
    letter-spacing: 0.07em;
    color: #fb923c;
    background: rgba(251, 146, 60, 0.12);
    padding: 1px 5px;
    border-radius: 4px;
  }

  .comment-time,
  .composer-hint {
    font-size: 10.5px;
    color: #52525b;
    flex: 0 0 auto;
  }

  .comment-actions {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    flex: 0 0 auto;
  }

  .c-mini-btn {
    border: none;
    background: transparent;
    color: #71717a;
    font-size: 9.5px;
    font-weight: 600;
    letter-spacing: 0.08em;
    padding: 3px 6px;
    border-radius: 4px;
    cursor: pointer;
    transition: color 120ms ease, background-color 120ms ease;
  }

  .c-mini-btn:hover {
    color: #e4e4e7;
    background: rgba(255, 255, 255, 0.06);
  }

  .composer-input {
    width: 100%;
    box-sizing: border-box;
    resize: vertical;
    min-height: 62px;
    padding: 8px 10px;
    border-radius: 6px;
    border: 1px solid #09090b;
    background: #101013;
    color: #f4f4f5;
    font-family: inherit;
    font-size: 12.5px;
    line-height: 1.5;
    box-shadow:
      inset 0 2px 4px rgba(0, 0, 0, 0.55),
      0 1px 0 rgba(255, 255, 255, 0.05);
  }

  .composer-input:focus {
    outline: none;
    border-color: rgba(250, 204, 21, 0.42);
  }

  .composer-input::placeholder {
    color: #52525b;
  }

  .composer-foot {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: 6px;
    margin-top: 8px;
  }

  .c-btn {
    height: 26px;
    padding: 0 10px;
    border-radius: 6px;
    border: 1px solid #09090b;
    font-size: 10px;
    font-weight: 600;
    letter-spacing: 0.08em;
    cursor: pointer;
    transition: color 130ms ease, background-color 130ms ease, border-color 130ms ease;
  }

  .c-btn.ghost {
    background: transparent;
    border-color: transparent;
    color: #71717a;
  }

  .c-btn.ghost:hover:enabled {
    color: #e4e4e7;
    background: rgba(255, 255, 255, 0.05);
  }

  .c-btn.primary {
    background: #1c1c21;
    color: #f4f4f5;
    box-shadow:
      inset 0 1px 2px rgba(0, 0, 0, 0.4),
      0 1px 0 rgba(255, 255, 255, 0.08);
  }

  .c-btn.primary:hover:enabled {
    background: #27272e;
    border-color: rgba(250, 204, 21, 0.45);
    color: #fde047;
  }

  .c-btn:disabled {
    opacity: 0.45;
    cursor: default;
  }

  .outdated-snippet {
    margin: 0 0 8px;
    padding: 5px 8px;
    border-radius: 5px;
    background: #0e0e11;
    color: #71717a;
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 11px;
    overflow-x: auto;
    max-height: 76px;
  }

  .comment-body {
    font-size: 12.5px;
    color: #e4e4e7;
    word-break: break-word;
  }

  .comment-body :global(p) {
    margin: 0 0 6px;
  }

  .comment-body :global(p:last-child) {
    margin-bottom: 0;
  }

  .comment-body :global(code) {
    font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
    font-size: 11.5px;
    background: rgba(255, 255, 255, 0.06);
    padding: 1px 4px;
    border-radius: 3px;
  }

  .comment-body :global(pre) {
    margin: 6px 0;
    padding: 7px 9px;
    border-radius: 5px;
    background: #0e0e11;
    overflow-x: auto;
  }

  .comment-body :global(ul),
  .comment-body :global(ol) {
    margin: 4px 0 6px;
    padding-left: 18px;
  }

  .resolution-box {
    margin-top: 8px;
    padding: 7px 9px;
    border-radius: 6px;
    background: #101014;
    border: 1px solid rgba(74, 222, 128, 0.16);
  }

  .resolution-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    margin-bottom: 4px;
  }

  .resolution-by {
    font-size: 9.5px;
    font-weight: 600;
    letter-spacing: 0.08em;
    color: #4ade80;
  }

  .resolution-text {
    font-size: 12px;
    color: #a1a1aa;
  }

  .resolution-text :global(p) {
    margin: 0;
  }

  .resolved-summary {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }

  .resolved-toggle {
    flex: 1 1 auto;
    min-width: 0;
    padding: 2px 0;
    border: none;
    background: transparent;
    color: #71717a;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    cursor: pointer;
    text-align: left;
    overflow: hidden;
    font-size: 11.5px;
    transition: color 120ms ease;
  }

  .resolved-toggle:hover {
    color: #d4d4d8;
  }

  .resolved-preview {
    color: #a1a1aa;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    flex: 0 1 auto;
  }

  .resolved-note-inline {
    color: #71717a;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    flex: 0 2 auto;
  }

  .edit-wrap {
    margin-top: 2px;
  }
</style>

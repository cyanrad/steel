<script lang="ts">
  import IconButton from './IconButton.svelte';
  import { onMount } from 'svelte';
  import { approvalHeading, approvalTitle } from './approvals.js';
  import {
    isActionableNotification,
    sortNotificationsForDisplay,
    type AppNotification,
  } from './notifications.js';

  let {
    open = false,
    items = [],
    busyApprovalIds = {},
    onSelectNotification,
    onResolveApproval,
    onDismiss,
    onClearPassive,
    onClose,
  }: {
    open?: boolean;
    items: AppNotification[];
    busyApprovalIds?: Record<string, boolean>;
    onSelectNotification: (item: AppNotification) => void;
    onResolveApproval: (approvalId: string, approved: boolean) => void;
    onDismiss: (id: string) => void;
    onClearPassive: () => void;
    onClose: () => void;
  } = $props();

  let nowMs = $state(Date.now());

  onMount(() => {
    const timer = setInterval(() => {
      nowMs = Date.now();
    }, 30_000);
    return () => clearInterval(timer);
  });

  const sorted = $derived(sortNotificationsForDisplay(items));
  const hasPassive = $derived(items.some((item) => !isActionableNotification(item)));

  const formatAge = (ts: number, current: number): string => {
    const diffSec = Math.max(0, Math.floor((current - ts) / 1000));
    if (diffSec < 60) return 'now';
    const diffMin = Math.floor(diffSec / 60);
    if (diffMin < 60) return `${diffMin}m`;
    const diffHr = Math.floor(diffMin / 60);
    if (diffHr < 24) return `${diffHr}h`;
    const diffDay = Math.floor(diffHr / 24);
    return `${diffDay}d`;
  };

  const contextLabel = (item: AppNotification): string => {
    const parts = [item.projectName, item.chatTitle].filter((s) => s && s.trim().length > 0);
    return parts.join(' // ') || 'Chat thread';
  };

  const handleKeydown = (e: KeyboardEvent): void => {
    if (open && e.key === 'Escape') {
      e.preventDefault();
      onClose();
    }
  };
</script>

<svelte:window onkeydown={handleKeydown} />

{#if open}
  <div class="scrim" role="presentation" onclick={onClose}></div>
{/if}

<aside
  class="notif-panel"
  class:open
  aria-label="Notifications"
  aria-hidden={!open}
>
  <header class="panel-head">
    <div class="head-left">
      <span class="head-title">NOTIFICATIONS</span>
      {#if items.length > 0}
        <span class="head-count">[ {items.length} ]</span>
      {/if}
    </div>
    {#if hasPassive}
      <IconButton
        compact
        icon="clear"
        label="Clear notifications that need no action"
        tabindex={open ? 0 : -1}
        onclick={onClearPassive}
      />
    {/if}
  </header>

  <div class="panel-body">
    {#if sorted.length === 0}
      <div class="empty-state">
        <span class="empty-title">ALL CLEAR</span>
        <p class="empty-copy">
          Agent questions, ticket and tool approvals, thread completions, and errors appear here.
        </p>
      </div>
    {:else}
      {#each sorted as item (item.id)}
        <div
          class="notif-card"
          class:kind-question={item.kind === 'question'}
          class:kind-approval={item.kind === 'approval'}
          class:kind-error={item.kind === 'error'}
          class:kind-done={item.kind === 'done'}
        >
          <div class="card-top">
            <button
              type="button"
              class="card-main"
              tabindex={open ? 0 : -1}
              disabled={!item.chatId}
              onclick={() => onSelectNotification(item)}
            >
              <div class="card-meta">
                <span class="led-dot" aria-hidden="true"></span>
                <span class="kind-label">
                  {#if item.kind === 'question'}
                    QUESTION ASKED
                  {:else if item.kind === 'approval'}
                    {approvalHeading(item)}
                  {:else if item.kind === 'error'}
                    THREAD ERROR
                  {:else}
                    THREAD DONE
                    {#if item.durationSeconds && item.durationSeconds > 0}
                      · {item.durationSeconds.toFixed(1)}s
                    {/if}
                  {/if}
                </span>
                <span class="age">{formatAge(item.createdAt, nowMs)}</span>
              </div>

              {#if item.kind === 'approval'}
                <div class="card-title">{approvalTitle(item)}</div>
              {:else if item.kind === 'question'}
                <div class="card-title">{item.title || 'Agent question'}</div>
                {#if item.prompt}
                  <p class="card-detail">{item.prompt}</p>
                {/if}
              {:else if item.kind === 'error'}
                <div class="card-title">{contextLabel(item)}</div>
                {#if item.errorMessage}
                  <p class="card-detail error-detail">{item.errorMessage}</p>
                {/if}
              {:else}
                <div class="card-title">{contextLabel(item)}</div>
                {#if item.outputFile}
                  <div class="card-context" title={item.outputFile}>Show in Explorer · {item.outputFile.split(/[\\/]/).pop()}</div>
                {/if}
              {/if}

              {#if item.kind === 'approval' || item.kind === 'question'}
                <div class="card-context">{contextLabel(item)}</div>
              {/if}
            </button>

            {#if !isActionableNotification(item)}
              <button
                type="button"
                class="dismiss-btn"
                aria-label="Dismiss notification"
                title="Dismiss"
                tabindex={open ? 0 : -1}
                onclick={() => onDismiss(item.id)}
              >
                <svg viewBox="0 0 12 12" fill="none" aria-hidden="true">
                  <line x1="2.75" y1="2.75" x2="9.25" y2="9.25" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" />
                  <line x1="9.25" y1="2.75" x2="2.75" y2="9.25" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" />
                </svg>
              </button>
            {/if}
          </div>

          {#if item.kind === 'approval' && item.approvalId}
            {@const busy = Boolean(busyApprovalIds[item.approvalId])}
            <div class="approval-actions">
              <button
                type="button"
                class="approval-btn accept"
                disabled={busy}
                tabindex={open ? 0 : -1}
                onclick={() => onResolveApproval(item.approvalId!, true)}
              >
                ACCEPT
              </button>
              <button
                type="button"
                class="approval-btn decline"
                disabled={busy}
                tabindex={open ? 0 : -1}
                onclick={() => onResolveApproval(item.approvalId!, false)}
              >
                DECLINE
              </button>
            </div>
          {/if}
        </div>
      {/each}
    {/if}
  </div>
</aside>

<style>
  .scrim {
    position: fixed;
    top: 36px;
    left: 0;
    right: 0;
    bottom: 0;
    z-index: 24;
    background: rgba(9, 9, 11, 0.34);
  }

  .notif-panel {
    position: fixed;
    top: 42px;
    left: 12px;
    max-height: calc(100vh - 54px);
    width: 348px;
    z-index: 26;
    display: flex;
    flex-direction: column;
    border-radius: 14px;
    background: var(--bg);
    border: 1px solid rgba(255, 255, 255, 0.07);
    box-shadow:
      0 22px 52px rgba(0, 0, 0, 0.72),
      inset 0 1px 0 rgba(255, 255, 255, 0.05);
    overflow: hidden;
    opacity: 0;
    transform: translateY(-10px);
    pointer-events: none;
    transition:
      opacity 180ms ease,
      transform 220ms cubic-bezier(0.22, 1, 0.36, 1);
  }

  .notif-panel.open {
    opacity: 1;
    transform: translateY(0);
    pointer-events: auto;
  }

  .panel-head {
    flex: 0 0 auto;
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 11px 14px;
    border-bottom: 1px solid rgba(255, 255, 255, 0.06);
    user-select: none;
  }

  .head-left {
    display: flex;
    align-items: center;
    gap: 7px;
  }

  .head-title {
    font-size: 10px;
    font-weight: 600;
    letter-spacing: 0.16em;
    color: #a1a1aa;
  }

  .head-count {
    font-size: 10px;
    letter-spacing: 0.08em;
    color: #52525b;
  }

  .panel-body {
    flex: 1 1 auto;
    min-height: 0;
    overflow-y: auto;
    padding: 10px;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .panel-body::-webkit-scrollbar {
    width: 5px;
  }

  .panel-body::-webkit-scrollbar-thumb {
    background: #27272a;
    border-radius: 3px;
  }

  .empty-state {
    padding: 28px 16px;
    text-align: center;
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 6px;
    user-select: none;
  }

  .empty-title {
    font-size: 10px;
    font-weight: 600;
    letter-spacing: 0.18em;
    color: #52525b;
  }

  .empty-copy {
    margin: 0;
    max-width: 240px;
    font-size: 12px;
    line-height: 1.5;
    color: #71717a;
  }

  .notif-card {
    border-radius: 10px;
    background: #141417;
    border: 1px solid #09090b;
    box-shadow:
      inset 0 2px 5px rgba(0, 0, 0, 0.5),
      0 1px 0 rgba(255, 255, 255, 0.06);
    padding: 10px 11px;
    display: flex;
    flex-direction: column;
    gap: 9px;
    transition: border-color 140ms ease, background-color 140ms ease;
  }

  .notif-card:hover {
    border-color: rgba(255, 255, 255, 0.1);
  }

  .card-top {
    display: flex;
    align-items: flex-start;
    gap: 6px;
  }

  .card-main {
    flex: 1 1 auto;
    min-width: 0;
    padding: 0;
    border: none;
    background: transparent;
    text-align: left;
    font: inherit;
    color: inherit;
    display: flex;
    flex-direction: column;
    gap: 4px;
    cursor: pointer;
  }

  .card-main:disabled {
    cursor: default;
  }

  .card-meta {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .led-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    flex: 0 0 auto;
  }

  .kind-question .led-dot {
    background: #60a5fa;
    box-shadow: 0 0 6px rgba(96, 165, 250, 0.75);
  }

  .kind-approval .led-dot {
    background: #fb923c;
    box-shadow: 0 0 6px rgba(251, 146, 60, 0.75);
  }

  .kind-error .led-dot {
    background: #f87171;
    box-shadow: 0 0 6px rgba(248, 113, 113, 0.75);
  }

  .kind-done .led-dot {
    background: #4ade80;
    box-shadow: 0 0 6px rgba(74, 222, 128, 0.65);
  }

  .kind-label {
    font-size: 9.5px;
    font-weight: 600;
    letter-spacing: 0.14em;
    color: #a1a1aa;
  }

  .kind-question .kind-label {
    color: #93c5fd;
  }

  .kind-approval .kind-label {
    color: #fdba74;
  }

  .kind-error .kind-label {
    color: #fca5a5;
  }

  .kind-done .kind-label {
    color: #86efac;
  }

  .age {
    margin-left: auto;
    font-size: 10px;
    color: #52525b;
    flex: 0 0 auto;
  }

  .card-title {
    font-size: 12.5px;
    font-weight: 500;
    line-height: 1.35;
    color: #e4e4e7;
    overflow: hidden;
    text-overflow: ellipsis;
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
  }

  .card-main:hover:not(:disabled) .card-title {
    color: #fafafa;
  }

  .card-detail {
    margin: 0;
    font-size: 11.5px;
    line-height: 1.45;
    color: #a1a1aa;
    overflow: hidden;
    text-overflow: ellipsis;
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
  }

  .error-detail {
    color: #fca5a5;
  }

  .card-context {
    font-size: 10.5px;
    color: #71717a;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .dismiss-btn {
    width: 22px;
    height: 22px;
    padding: 0;
    flex: 0 0 auto;
    border-radius: 6px;
    border: 1px solid transparent;
    background: transparent;
    color: #52525b;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    cursor: pointer;
    transition: color 140ms ease, background-color 140ms ease, border-color 140ms ease;
  }

  .dismiss-btn svg {
    width: 11px;
    height: 11px;
  }

  .dismiss-btn:hover {
    color: #e4e4e7;
    background: rgba(255, 255, 255, 0.06);
    border-color: rgba(255, 255, 255, 0.08);
  }

  .approval-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    padding-top: 2px;
  }

  .approval-btn {
    flex: 1 1 0;
    padding: 6px 10px;
    border-radius: 7px;
    border: 1px solid rgba(255, 255, 255, 0.09);
    background: #1b1b20;
    font: inherit;
    font-size: 10px;
    font-weight: 600;
    letter-spacing: 0.14em;
    color: #d4d4d8;
    cursor: pointer;
    transition: background-color 140ms ease, border-color 140ms ease, color 140ms ease;
  }

  .approval-btn.accept {
    background: rgba(34, 197, 94, 0.12);
    border-color: rgba(74, 222, 128, 0.28);
    color: #86efac;
  }

  .approval-btn.accept:hover:not(:disabled) {
    background: rgba(34, 197, 94, 0.22);
    border-color: rgba(74, 222, 128, 0.48);
    color: #bbf7d0;
  }

  .approval-btn.decline:hover:not(:disabled) {
    background: rgba(239, 68, 68, 0.14);
    border-color: rgba(248, 113, 113, 0.35);
    color: #fca5a5;
  }

  .approval-btn:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }
</style>

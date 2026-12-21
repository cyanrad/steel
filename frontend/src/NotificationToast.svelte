<script lang="ts">
  import { fly } from 'svelte/transition';
  import { approvalHeading, approvalTitle } from './approvals.js';
  import type { AppNotification } from './notifications.js';

  let {
    items = [],
    busyApprovalIds = {},
    onSelectNotification,
    onResolveApproval,
    onDismissToast,
    onHoverChange,
  }: {
    items: AppNotification[];
    busyApprovalIds?: Record<string, boolean>;
    onSelectNotification: (item: AppNotification) => void;
    onResolveApproval: (approvalId: string, approved: boolean) => void;
    onDismissToast: (id: string) => void;
    onHoverChange?: (id: string, hovering: boolean) => void;
  } = $props();

  const contextLabel = (item: AppNotification): string => {
    const parts = [item.projectName, item.chatTitle].filter((s) => s && s.trim().length > 0);
    return parts.join(' // ') || 'Chat thread';
  };
</script>

{#if items.length > 0}
  <div class="toast-stack" role="region" aria-label="Live notifications" aria-live="polite">
    {#each items as item (item.id)}
      <div
        class="toast-box"
        role="status"
        class:kind-question={item.kind === 'question'}
        class:kind-approval={item.kind === 'approval'}
        class:kind-error={item.kind === 'error'}
        class:kind-done={item.kind === 'done'}
        in:fly={{ y: -16, duration: 220 }}
        out:fly={{ y: -12, duration: 160 }}
        onmouseenter={() => onHoverChange?.(item.id, true)}
        onmouseleave={() => onHoverChange?.(item.id, false)}
      >
        <div class="toast-accent" aria-hidden="true"></div>

        <div class="toast-body">
          <div class="toast-top">
            <button
              type="button"
              class="toast-main"
              disabled={!item.chatId}
              onclick={() => onSelectNotification(item)}
            >
              <div class="toast-meta">
                <span class="led-dot" aria-hidden="true"></span>
                <span class="kind-label">
                  {#if item.kind === 'question'}
                    QUESTION ASKED
                  {:else if item.kind === 'approval'}
                    {approvalHeading(item)}
                  {:else if item.kind === 'error'}
                    THREAD ERROR
                  {:else}
                    THREAD COMPLETE
                    {#if item.durationSeconds && item.durationSeconds > 0}
                      · {item.durationSeconds.toFixed(1)}s
                    {/if}
                  {/if}
                </span>
              </div>

              {#if item.kind === 'approval'}
                <div class="toast-title">{approvalTitle(item)}</div>
                <div class="toast-context">{contextLabel(item)}</div>
              {:else if item.kind === 'question'}
                <div class="toast-title">{item.title || 'Agent question'}</div>
                {#if item.prompt}
                  <p class="toast-detail">{item.prompt}</p>
                {/if}
                <div class="toast-context">{contextLabel(item)}</div>
              {:else if item.kind === 'error'}
                <div class="toast-title">{contextLabel(item)}</div>
                {#if item.errorMessage}
                  <p class="toast-detail error-detail">{item.errorMessage}</p>
                {/if}
              {:else}
                <div class="toast-title">{contextLabel(item)}</div>
                {#if item.outputFile}
                  <div class="toast-context" title={item.outputFile}>Show in Explorer · {item.outputFile.split(/[\\/]/).pop()}</div>
                {/if}
              {/if}
            </button>

            <button
              type="button"
              class="toast-close"
              aria-label="Dismiss banner"
              title="Dismiss"
              onclick={() => onDismissToast(item.id)}
            >
              <svg viewBox="0 0 12 12" fill="none" aria-hidden="true">
                <line x1="2.75" y1="2.75" x2="9.25" y2="9.25" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" />
                <line x1="9.25" y1="2.75" x2="2.75" y2="9.25" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" />
              </svg>
            </button>
          </div>

          {#if item.kind === 'approval' && item.approvalId}
            {@const busy = Boolean(busyApprovalIds[item.approvalId])}
            <div class="toast-actions">
              <button
                type="button"
                class="toast-action accept"
                disabled={busy}
                onclick={() => {
                  onDismissToast(item.id);
                  onResolveApproval(item.approvalId!, true);
                }}
              >
                ACCEPT
              </button>
              <button
                type="button"
                class="toast-action decline"
                disabled={busy}
                onclick={() => {
                  onDismissToast(item.id);
                  onResolveApproval(item.approvalId!, false);
                }}
              >
                DECLINE
              </button>
            </div>
          {/if}
        </div>
      </div>
    {/each}
  </div>
{/if}

<style>
  .toast-stack {
    position: fixed;
    top: 46px;
    left: 50%;
    transform: translateX(-50%);
    z-index: 35;
    width: min(440px, calc(100vw - 32px));
    display: flex;
    flex-direction: column;
    gap: 8px;
    pointer-events: none;
  }

  .toast-box {
    pointer-events: auto;
    position: relative;
    display: flex;
    align-items: stretch;
    border-radius: 12px;
    background: #16161b;
    border: 1px solid rgba(255, 255, 255, 0.11);
    box-shadow:
      0 18px 42px rgba(0, 0, 0, 0.72),
      0 2px 10px rgba(0, 0, 0, 0.5),
      inset 0 1px 0 rgba(255, 255, 255, 0.07);
    overflow: hidden;
    transition: border-color 150ms ease, transform 150ms ease;
  }

  .toast-box:hover {
    border-color: rgba(255, 255, 255, 0.18);
  }

  .toast-accent {
    width: 3px;
    flex: 0 0 3px;
    background: #71717a;
  }

  .kind-question .toast-accent {
    background: #60a5fa;
    box-shadow: 0 0 10px rgba(96, 165, 250, 0.65);
  }

  .kind-approval .toast-accent {
    background: #fb923c;
    box-shadow: 0 0 10px rgba(251, 146, 60, 0.65);
  }

  .kind-error .toast-accent {
    background: #f87171;
    box-shadow: 0 0 10px rgba(248, 113, 113, 0.65);
  }

  .kind-done .toast-accent {
    background: #4ade80;
    box-shadow: 0 0 10px rgba(74, 222, 128, 0.6);
  }

  .toast-body {
    flex: 1 1 auto;
    min-width: 0;
    padding: 11px 12px 11px 13px;
    display: flex;
    flex-direction: column;
    gap: 9px;
  }

  .toast-top {
    display: flex;
    align-items: flex-start;
    gap: 8px;
  }

  .toast-main {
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

  .toast-main:disabled {
    cursor: default;
  }

  .toast-meta {
    display: flex;
    align-items: center;
    gap: 7px;
  }

  .led-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    flex: 0 0 auto;
  }

  .kind-question .led-dot {
    background: #60a5fa;
    box-shadow: 0 0 8px rgba(96, 165, 250, 0.85);
  }

  .kind-approval .led-dot {
    background: #fb923c;
    box-shadow: 0 0 8px rgba(251, 146, 60, 0.85);
  }

  .kind-error .led-dot {
    background: #f87171;
    box-shadow: 0 0 8px rgba(248, 113, 113, 0.85);
  }

  .kind-done .led-dot {
    background: #4ade80;
    box-shadow: 0 0 8px rgba(74, 222, 128, 0.78);
  }

  .kind-label {
    font-size: 10px;
    font-weight: 600;
    letter-spacing: 0.16em;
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

  .toast-title {
    font-size: 13px;
    font-weight: 500;
    line-height: 1.35;
    color: #f4f4f5;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .toast-detail {
    margin: 0;
    font-size: 11.5px;
    line-height: 1.4;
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

  .toast-context {
    font-size: 10.5px;
    color: #71717a;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .toast-close {
    width: 22px;
    height: 22px;
    padding: 0;
    flex: 0 0 auto;
    border-radius: 6px;
    border: 1px solid transparent;
    background: transparent;
    color: #71717a;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    cursor: pointer;
    transition: color 140ms ease, background-color 140ms ease, border-color 140ms ease;
  }

  .toast-close svg {
    width: 11px;
    height: 11px;
  }

  .toast-close:hover {
    color: #f4f4f5;
    background: rgba(255, 255, 255, 0.07);
    border-color: rgba(255, 255, 255, 0.1);
  }

  .toast-actions {
    display: flex;
    align-items: center;
    gap: 7px;
  }

  .toast-action {
    flex: 1 1 0;
    padding: 6px 10px;
    border-radius: 7px;
    border: 1px solid rgba(255, 255, 255, 0.1);
    background: #1d1d23;
    font: inherit;
    font-size: 10px;
    font-weight: 600;
    letter-spacing: 0.14em;
    color: #d4d4d8;
    cursor: pointer;
    transition: background-color 140ms ease, border-color 140ms ease, color 140ms ease;
  }

  .toast-action.accept {
    background: rgba(34, 197, 94, 0.14);
    border-color: rgba(74, 222, 128, 0.34);
    color: #86efac;
  }

  .toast-action.accept:hover:not(:disabled) {
    background: rgba(34, 197, 94, 0.24);
    border-color: rgba(74, 222, 128, 0.55);
    color: #bbf7d0;
  }

  .toast-action.decline:hover:not(:disabled) {
    background: rgba(239, 68, 68, 0.16);
    border-color: rgba(248, 113, 113, 0.4);
    color: #fca5a5;
  }

  .toast-action:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }
</style>

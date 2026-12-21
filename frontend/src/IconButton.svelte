<script module lang="ts">
  const paths = {
    add: 'M8 2.5v11M2.5 8h11',
    close: 'M3.5 3.5l9 9m0-9-9 9',
    clear: 'M2 4h12M2 8h8m-8 4h5m3-2 4 4m0-4-4 4',
    reset: 'M2 3v4h4M2 7a6 6 0 1 1 1 4',
    refresh: 'M14 2v4h-4M2 14v-4h4M2.5 6a5.8 5.8 0 0 1 11.3 0M13.5 10a5.8 5.8 0 0 1-11.3 0',
    save: 'M2 2h9l3 3v9H2ZM5 2v4h5V2M5 14V9h6v5',
    history: 'M2 2.5v4h4M2 6.5a6 6 0 1 1 1 5M8 5v3l2.5 1.5',
    table: 'M2 2.5h12v11H2ZM2 6h12M2 10h12M6 6v7.5',
    previous: 'M10 3 5 8l5 5',
    next: 'M6 3l5 5-5 5',
    fetch: 'M4 11a3 3 0 0 1-.3-6A4.5 4.5 0 0 1 12.4 5a3 3 0 0 1-.4 6M8 7v7m-2.5-2.5L8 14l2.5-2.5',
    pull: 'M8 2v10M3.5 7.5 8 12l4.5-4.5M3 14h10',
    push: 'M8 14V4M3.5 8.5 8 4l4.5 4.5M3 2h10',
    commit: 'M1 8h3.5m7 0H15M4.5 8a3.5 3.5 0 1 0 7 0 3.5 3.5 0 1 0-7 0',
    commitPush: 'M1 9h2m5 0h2M3 9a2.5 2.5 0 1 0 5 0 2.5 2.5 0 1 0-5 0M12 13V3m-3 3 3-3 3 3',
    stash: 'M2 9v5h12V9M8 2v9M4.5 7.5 8 11l3.5-3.5',
    pop: 'M2 9v5h12V9M8 11V2M4.5 5.5 8 2l3.5 3.5',
    remove: 'M2.5 8h11',
    checkout: 'M4 2v8M2 12a2 2 0 1 0 4 0 2 2 0 1 0-4 0M4 10c0-5 8-1 8-8m-3 3 3-3 3 3',
    closePr: 'M1.75 8a6.25 6.25 0 1 0 12.5 0 6.25 6.25 0 1 0-12.5 0M6 6l4 4m0-4-4 4',
    resolve: 'M1.75 8a6.25 6.25 0 1 0 12.5 0 6.25 6.25 0 1 0-12.5 0M5 8l2 2 4-4',
    merge: 'M4 5v6M2.5 3.5a1.5 1.5 0 1 0 3 0 1.5 1.5 0 1 0-3 0M2.5 12.5a1.5 1.5 0 1 0 3 0 1.5 1.5 0 1 0-3 0M4 5c0 5 8 1 8 6M10.5 12.5a1.5 1.5 0 1 0 3 0 1.5 1.5 0 1 0-3 0',
    ticket: 'M13.5 9.5V13H2v-3a2 2 0 0 0 0-4V3h5m5-2v6M9 4h6M6 6v1m0 2v1',
    external: 'M7 3H2v11h11V9M9 2h5v5M14 2 7 9',
    send: 'M1.5 2 15 8 1.5 14 4 8ZM4 8h5',
    retryFailed: 'M2 3v4h4M2 7a6 6 0 1 1 1 4M8.5 5v3.5m0 2.5v.1',
    comment: 'M2.5 3.25h11a1 1 0 0 1 1 1v6.25a1 1 0 0 1-1 1H6.75L3.25 14v-2.5H2.5a1 1 0 0 1-1-1V4.25a1 1 0 0 1 1-1Z',
    edit: 'M11.2 2.3a1.5 1.5 0 0 1 2.1 2.1L5.8 11.9 2.5 13l1.1-3.3Z',
    trash: 'M3 4.5h10M6 4.5V3h4v1.5M4.5 4.5l.6 8.5a1 1 0 0 0 1 .9h3.8a1 1 0 0 0 1-.9l.6-8.5',
  };
</script>

<script lang="ts">
  import type { HTMLButtonAttributes } from 'svelte/elements';

  let {
    icon, label, count = 0, compact = false, led = false, danger = false, busy = false,
    type = 'button', ...attrs
  }: HTMLButtonAttributes & {
    icon: keyof typeof paths;
    label: string;
    count?: number;
    compact?: boolean;
    led?: boolean | 'nav';
    danger?: boolean;
    busy?: boolean;
  } = $props();
</script>

<button
  {type}
  title={label}
  aria-label={count > 0 ? `${label} (${count})` : label}
  aria-busy={busy || undefined}
  class:compact
  class:led={!!led}
  class:nav={led === 'nav'}
  class:danger
  {...attrs}
>
  <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4"
    stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
    <path class:groove={!!led} d={busy ? 'M14 8a6 6 0 1 1-6-6' : paths[icon]} />
    {#if led && !busy}
      <path class="leds" d={paths[icon]} />
    {/if}
  </svg>
  {#if count > 0}<span aria-hidden="true">{count}</span>{/if}
</button>

<style>
  button {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex: none;
    vertical-align: middle;
    gap: 3px;
    min-width: 28px;
    height: 28px;
    padding: 0 5px;
    border: 1px solid #09090b;
    border-radius: 7px;
    background: #141417;
    box-shadow: inset 0 1px 3px #0008, 0 1px 0 #ffffff12;
    color: #a1a1aa;
    cursor: pointer;
    transition: color 140ms ease, background-color 140ms ease, border-color 140ms ease;
  }

  .compact {
    min-width: 24px;
    height: 24px;
    padding: 0 4px;
    border-color: transparent;
    background: transparent;
    box-shadow: none;
  }

  svg { width: 15px; height: 15px; }
  .compact svg { width: 14px; height: 14px; }
  span { font-size: 10px; font-variant-numeric: tabular-nums; }

  button:is(:hover, :focus-visible, [aria-expanded="true"]):enabled {
    color: #f4f4f5;
  }

  button:not(.led):is(:hover, :focus-visible, [aria-expanded="true"]):enabled {
    background: #ffffff0c;
    border-color: #ffffff24;
  }

  .led {
    border: none;
    background: transparent;
    box-shadow: none;
  }

  .led svg { overflow: visible; }
  .groove, .leds { transition: opacity 150ms ease; }
  .leds {
    opacity: 0;
    stroke-width: 1.55;
    stroke-dasharray: 0.01 1.98;
  }

  .led:not(.nav) .leds,
  .nav:enabled:is(:hover, :focus-visible) .leds {
    filter: drop-shadow(0 0 2px #f4f4f5f2) drop-shadow(0 0 7px #d4d4d8a6);
  }

  .led:enabled:is(:hover, :focus-visible) .groove { opacity: 0.3; }
  .led:enabled:is(:hover, :focus-visible) .leds { opacity: 1; }

  button.danger:is(:hover, :focus-visible):enabled {
    color: #fca5a5;
    border-color: #f8717155;
  }

  button:focus-visible { outline: 1px solid currentColor; outline-offset: 1px; }
  button:disabled { opacity: 0.4; cursor: default; }

  /* Match the titlebar controls while retaining the padded 16-unit icon paths. */
  .nav {
    min-width: 34px;
    transition: transform 90ms ease, color 180ms ease;
  }

  .nav:enabled:active { transform: translateY(0.5px); }
  .nav:focus-visible {
    outline-color: rgba(255, 255, 255, 0.25);
    outline-offset: -2px;
    border-radius: 4px;
  }

  .nav svg { width: 14px; height: 14px; }
  .nav .groove, .nav .leds {
    transition: stroke 180ms ease, opacity 180ms ease, filter 180ms ease;
  }

  .nav:not([aria-busy="true"]) .groove {
    stroke: #52525b;
    stroke-width: 1.7;
    filter: drop-shadow(0 -1px 0 rgba(0, 0, 0, 0.95))
      drop-shadow(0 0.75px 0 rgba(255, 255, 255, 0.22));
  }

  .nav:enabled:is(:hover, :focus-visible) .groove {
    stroke: #a1a1aa;
    opacity: 0.45;
    filter: drop-shadow(0 0 3px rgba(212, 212, 216, 0.4));
  }

  .nav .leds {
    stroke: none;
    stroke-width: 1.77;
  }

  .nav:enabled:is(:hover, :focus-visible) .leds { stroke: #f4f4f5; }

  @media (prefers-reduced-motion: no-preference) {
    button[aria-busy="true"] svg { animation: spin 900ms linear infinite; }
  }

  @keyframes spin { to { transform: rotate(360deg); } }
</style>

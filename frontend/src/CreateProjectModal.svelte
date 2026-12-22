<script lang="ts">
  import { onMount } from 'svelte';
  import { CreateProject } from '../bindings/steel/internal/store/store.js';
  import type { Project } from '../bindings/steel/internal/store/models.js';

  let {
    folder,
    onCreated,
    onCancel,
  }: {
    folder: string;
    onCreated: (project: Project) => void;
    onCancel: () => void;
  } = $props();

  let name = $state('');
  let error = $state('');
  let saving = $state(false);
  let inputEl: HTMLInputElement | undefined = $state();
  let backdropPointerDown = false;

  onMount(() => {
    inputEl?.focus();
  });

  const submit = async (e: SubmitEvent): Promise<void> => {
    e.preventDefault();
    const trimmed = name.trim();
    if (!trimmed || saving) {
      if (!trimmed) error = 'Enter a project name';
      return;
    }

    saving = true;
    error = '';
    try {
      const project = await CreateProject({
        name: trimmed,
        folder,
        description: '',
        documentation: '',
        context: '',
      });
      onCreated(project);
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
      saving = false;
    }
  };

  const handleKeydown = (e: KeyboardEvent): void => {
    if (e.key === 'Escape' && !saving) {
      onCancel();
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
  <div class="modal" role="dialog" aria-modal="true" aria-labelledby="modal-title">
    <form class="form" onsubmit={submit}>
      <p id="modal-title" class="modal-title">Enter Project Name</p>

      <input
        bind:this={inputEl}
        bind:value={name}
        type="text"
        class="pill-input"
        aria-label="Project name"
        disabled={saving}
      />

      {#if error}
        <p class="error" role="alert">{error}</p>
      {/if}

      <p class="folder-path">{folder}</p>
    </form>
  </div>
</div>

<style>
  .backdrop {
    position: fixed;
    inset: 0;
    z-index: 30;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 24px;
    background: rgba(9, 9, 11, 0.72);
    backdrop-filter: blur(4px);
  }

  .modal {
    width: min(420px, 100%);
    padding: 24px 24px 20px;
    border-radius: 18px;
    background: var(--bg);
    border: 1px solid #27272a;
    box-shadow:
      0 20px 50px rgba(0, 0, 0, 0.65),
      inset 0 1px 0 rgba(255, 255, 255, 0.05);
  }

  .form {
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .modal-title {
    margin: 0;
    padding: 0 4px;
    font-size: 16px;
    font-weight: 500;
    color: #e4e4e7;
    letter-spacing: -0.01em;
    user-select: none;
  }

  /* Pill-rounded text field using the exact same carved metal recess as .etched-well. */
  .pill-input {
    width: 100%;
    padding: 13px 20px;
    border-radius: 999px;
    background: #141417;
    border: 1px solid #09090b;
    box-shadow:
      inset 0 2px 5px rgba(0, 0, 0, 0.55),
      0 1px 0 rgba(255, 255, 255, 0.09);
    color: #e4e4e7;
    caret-color: #e4e4e7;
    font-size: 14.5px;
    letter-spacing: -0.01em;
    outline: none;
  }

  .error {
    margin: 0;
    padding: 0 6px;
    font-size: 12px;
    color: #f87171;
    user-select: none;
  }

  .folder-path {
    margin: 0;
    padding: 0 6px;
    font-size: 12px;
    line-height: 1.45;
    color: #52525b;
    overflow-wrap: anywhere;
    user-select: none;
  }
</style>

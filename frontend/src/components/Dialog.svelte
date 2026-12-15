<script lang="ts">
  import X from "@lucide/svelte/icons/x";
  import { onMount, type Snippet } from "svelte";
  import { focusable, wrapTarget } from "../lib/trap";

  let {
    title,
    onclose,
    drawer = false,
    narrow = false,
    canCancel = () => true,
    children,
  }: {
    title: string;
    onclose: () => void;
    drawer?: boolean;
    narrow?: boolean;
    canCancel?: () => boolean;
    children: Snippet<[() => void]>;
  } = $props();

  const id = `dialog-${Math.random().toString(36).slice(2)}`;
  let dialog: HTMLDialogElement;
  let body: HTMLDivElement;
  let opener: Element | null = null;

  onMount(() => {
    opener = document.activeElement;
    dialog.showModal();
    focusable(body)[0]?.focus();
    return () => {
      if (dialog.open) dialog.close();
    };
  });

  function closed() {
    if (opener instanceof HTMLElement && opener.isConnected) opener.focus();
    onclose();
  }

  function close() {
    dialog.close();
  }

  function cancel(event: Event) {
    if (!canCancel()) event.preventDefault();
  }

  function keydown(event: KeyboardEvent) {
    if (event.key !== "Tab") return;
    const target = wrapTarget(focusable(dialog), document.activeElement, event.shiftKey);
    if (!target) return;
    event.preventDefault();
    target.focus();
  }
</script>

<dialog
  bind:this={dialog}
  class:drawer
  class:narrow
  aria-labelledby={id}
  onclose={closed}
  oncancel={cancel}
  onkeydown={keydown}
>
  <div class="head">
    <h2 {id}>{title}</h2>
    <button type="button" class="btn icon" aria-label="Close" disabled={!canCancel()} onclick={close}>
      <X size={18} />
    </button>
  </div>
  <div class="body" bind:this={body}>
    {@render children(close)}
  </div>
</dialog>

<style>
  dialog {
    width: 640px;
    max-width: calc(100vw - 32px);
    max-height: calc(100vh - 110px);
    margin: 72px auto auto;
    padding: 0;
    overflow: hidden;
    background: var(--surface);
    color: var(--text);
    border-radius: var(--radius-lg);
    border: 1px solid var(--line);
    box-shadow: var(--shadow);
  }

  dialog[open] {
    display: flex;
    flex-direction: column;
  }

  dialog.narrow {
    width: 520px;
  }

  dialog.drawer {
    width: 720px;
    max-width: 100vw;
    height: 100vh;
    max-height: 100vh;
    margin: 0 0 0 auto;
    border-width: 0 0 0 1px;
    border-radius: 0;
  }

  .head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 20px 24px 0;
  }

  .drawer .head {
    padding: 16px 24px;
    border-bottom: 1px solid var(--line);
  }

  .head .btn:disabled {
    visibility: hidden;
  }

  .body {
    flex: 1;
    min-height: 0;
    overflow: auto;
    display: flex;
    flex-direction: column;
    gap: 18px;
    padding: 20px 24px 24px;
  }

  .drawer .body {
    padding: 24px 24px 0;
  }

  .drawer .body :global(.actions) {
    position: sticky;
    bottom: 0;
    margin: auto -24px 0;
    padding: 12px 24px;
    background: var(--surface);
    border-top: 1px solid var(--line);
  }

  .drawer .body :global(form) {
    flex: 1;
  }

  dialog::backdrop {
    background: rgba(21, 25, 39, 0.45);
  }

  :global(:root[data-theme="dark"]) dialog::backdrop {
    background: rgba(0, 0, 0, 0.6);
  }

  @media (max-width: 560px) {
    dialog:not(.drawer) {
      margin-top: 16px;
      max-height: calc(100vh - 32px);
    }

    .head,
    .drawer .head {
      padding-left: 16px;
      padding-right: 16px;
    }

    .body {
      padding: 16px;
    }

    .drawer .body {
      padding: 16px 16px 0;
    }

    .drawer .body :global(.actions) {
      margin: auto -16px 0;
      padding: 12px 16px;
    }
  }
</style>

<script lang="ts">
  import { onMount, type Snippet } from "svelte";

  let {
    title,
    onclose,
    narrow = false,
    canCancel = () => true,
    children,
  }: {
    title: string;
    onclose: () => void;
    narrow?: boolean;
    canCancel?: () => boolean;
    children: Snippet<[() => void]>;
  } = $props();

  const id = `dialog-${Math.random().toString(36).slice(2)}`;
  let dialog: HTMLDialogElement;
  let opener: Element | null = null;

  onMount(() => {
    opener = document.activeElement;
    dialog.showModal();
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
</script>

<dialog bind:this={dialog} class:narrow aria-labelledby={id} onclose={closed} oncancel={cancel}>
  <h2 {id}>{title}</h2>
  {@render children(close)}
</dialog>

<style>
  dialog {
    width: 640px;
    max-width: calc(100vw - 32px);
    max-height: calc(100vh - 110px);
    margin: 72px auto auto;
    overflow: auto;
    background: var(--surface);
    color: var(--text);
    border-radius: 10px;
    border: 1px solid var(--line);
    box-shadow: 0 20px 50px rgba(0, 0, 0, 0.25);
    padding: 28px;
  }

  dialog[open] {
    display: flex;
    flex-direction: column;
    gap: 18px;
  }

  dialog.narrow {
    width: 520px;
  }

  dialog::backdrop {
    background: rgba(17, 24, 39, 0.45);
  }

  :global(:root[data-theme="dark"]) dialog::backdrop {
    background: rgba(0, 0, 0, 0.6);
  }

  @media (max-width: 560px) {
    dialog {
      margin-top: 16px;
      max-height: calc(100vh - 32px);
      padding: 20px;
    }
  }
</style>

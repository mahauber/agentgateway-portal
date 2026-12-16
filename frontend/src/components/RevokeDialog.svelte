<script lang="ts">
  import { errorMessage } from "../lib/api";
  import Dialog from "./Dialog.svelte";

  let {
    name,
    revoke,
    onclose,
    onrevoked,
  }: {
    name: string;
    revoke: (reason: string, confirmName: string) => Promise<unknown>;
    onclose: () => void;
    onrevoked: () => void;
  } = $props();

  const uid = Math.random().toString(36).slice(2);
  let reason = $state("");
  let confirm = $state("");
  let reasonError = $state("");
  let failure = $state("");
  let busy = $state(false);
  const matches = $derived(confirm === name);

  async function submit(event: SubmitEvent, close: () => void) {
    event.preventDefault();
    reasonError = reason.trim() ? "" : "A reason is required.";
    failure = "";
    if (reasonError || !matches) return;
    busy = true;
    try {
      await revoke(reason.trim(), confirm);
      close();
      onrevoked();
    } catch (error) {
      failure = errorMessage(error);
    } finally {
      busy = false;
    }
  }
</script>

<Dialog title={`Revoke ${name}?`} narrow {onclose}>
  {#snippet children(close)}
    <form class="stack" novalidate onsubmit={(e) => submit(e, close)}>
      <div>
        Calls with this key get <b>401</b> within seconds. This also ends a rotation in progress. The name stays reserved;
        its revisions and cost data are kept.
      </div>
      <div class="field">
        <label class="label strong" for="reason-{uid}">Reason</label>
        <input
          id="reason-{uid}"
          class="input"
          bind:value={reason}
          aria-invalid={reasonError ? "true" : undefined}
          aria-describedby="reason-hint-{uid}"
        />
        <span id="reason-hint-{uid}" class="error-text">{reasonError}</span>
      </div>
      <div class="field">
        <label class="label strong" for="confirm-{uid}">Type the name to confirm</label>
        <input
          id="confirm-{uid}"
          class="input mono"
          autocomplete="off"
          spellcheck="false"
          bind:value={confirm}
        />
      </div>
      {#if failure}<div class="card alert" role="alert">{failure}</div>{/if}
      <div class="actions">
        <button type="button" class="btn" onclick={close}>Cancel</button>
        <button type="submit" class="danger" disabled={!matches || busy}>Revoke key</button>
      </div>
    </form>
  {/snippet}
</Dialog>

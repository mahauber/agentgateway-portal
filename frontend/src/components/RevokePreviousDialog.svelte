<script lang="ts">
  import { ApiError, api, errorMessage } from "../lib/api";
  import { gateways } from "../lib/gateways.svelte";
  import Dialog from "./Dialog.svelte";

  let {
    name,
    etag,
    onclose,
    onrevoked,
    onconflict,
  }: { name: string; etag: string; onclose: () => void; onrevoked: () => void; onconflict: () => void } = $props();

  const uid = Math.random().toString(36).slice(2);
  let reason = $state("");
  let reasonError = $state("");
  let failure = $state("");
  let busy = $state(false);

  async function submit(event: SubmitEvent, close: () => void) {
    event.preventDefault();
    reasonError = reason.trim() ? "" : "A reason is required.";
    failure = "";
    if (reasonError) return;
    busy = true;
    try {
      await api.revokePrevious(name, etag, reason.trim(), gateways.selected);
      close();
      onrevoked();
    } catch (error) {
      if (error instanceof ApiError && error.status === 409) {
        close();
        onconflict();
      } else {
        failure = errorMessage(error);
      }
    } finally {
      busy = false;
    }
  }
</script>

<Dialog title={`Revoke the previous key of ${name}?`} narrow {onclose}>
  {#snippet children(close)}
    <form class="stack" novalidate onsubmit={(e) => submit(e, close)}>
      <div>The previous key stops working now. The current key keeps working.</div>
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
      {#if failure}<div class="card alert" role="alert">{failure}</div>{/if}
      <div class="actions">
        <button type="button" class="btn" onclick={close}>Cancel</button>
        <button type="submit" class="danger" disabled={busy}>Revoke previous key</button>
      </div>
    </form>
  {/snippet}
</Dialog>

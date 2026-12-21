<script lang="ts">
  import { ApiError, errorMessage } from "../lib/api";
  import Dialog from "./Dialog.svelte";

  let {
    name,
    email,
    unbind,
    onclose,
    onunbound,
    onconflict,
  }: {
    name: string;
    email: string;
    unbind: (reason: string) => Promise<unknown>;
    onclose: () => void;
    onunbound: () => void;
    onconflict: () => void;
  } = $props();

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
      await unbind(reason.trim());
      close();
      onunbound();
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

<Dialog title={`Unbind the owner of ${name}?`} narrow {onclose}>
  {#snippet children(close)}
    <form class="stack" novalidate onsubmit={(e) => submit(e, close)}>
      <div>
        The owner matches by the e-mail address {email} again. The portal binds the key anew, within about a minute, to
        the person signed in with that address, once exactly one is.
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
      {#if failure}<div class="card alert" role="alert">{failure}</div>{/if}
      <div class="actions">
        <button type="button" class="btn" onclick={close}>Cancel</button>
        <button type="submit" class="danger" disabled={busy}>Unbind owner</button>
      </div>
    </form>
  {/snippet}
</Dialog>

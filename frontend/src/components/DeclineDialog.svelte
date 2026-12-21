<script lang="ts">
  import { errorMessage } from "../lib/api";
  import { formatAmount } from "../lib/money";
  import { targetLabel } from "../lib/requests";
  import type { BudgetRequest } from "../lib/types";
  import Dialog from "./Dialog.svelte";

  let {
    request,
    decline,
    onclose,
    ondeclined,
  }: {
    request: BudgetRequest;
    decline: (reason: string) => Promise<unknown>;
    onclose: () => void;
    ondeclined: () => void;
  } = $props();

  const uid = Math.random().toString(36).slice(2);
  let reason = $state("");
  let error = $state("");
  let failure = $state("");
  let busy = $state(false);

  async function submit(event: SubmitEvent, close: () => void) {
    event.preventDefault();
    error = reason.trim() ? "" : "Tell the person why.";
    failure = "";
    if (error) return;
    busy = true;
    try {
      await decline(reason.trim());
      close();
      ondeclined();
    } catch (e) {
      failure = errorMessage(e);
    } finally {
      busy = false;
    }
  }
</script>

<Dialog title="Decline: {targetLabel(request.target)}" narrow {onclose}>
  {#snippet children(close)}
    <form class="stack" novalidate onsubmit={(e) => submit(e, close)}>
      <div>{request.requester.name} asks for {formatAmount(request.amount)}: “{request.reason}”. The person sees your reason on My usage.</div>
      <div class="field">
        <label class="label strong" for="reason-{uid}">Reason</label>
        <input
          id="reason-{uid}"
          class="input"
          bind:value={reason}
          maxlength="500"
          aria-invalid={error ? "true" : undefined}
          aria-describedby="reason-hint-{uid}"
        />
        <span id="reason-hint-{uid}" class="error-text">{error}</span>
      </div>
      {#if failure}<div class="card alert" role="alert">{failure}</div>{/if}
      <div class="actions">
        <button type="button" class="btn" onclick={close}>Cancel</button>
        <button type="submit" class="danger" disabled={busy}>Decline request</button>
      </div>
    </form>
  {/snippet}
</Dialog>

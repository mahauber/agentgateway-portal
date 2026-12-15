<script lang="ts">
  import { untrack } from "svelte";
  import { api, errorMessage } from "../lib/api";
  import { gateways } from "../lib/gateways.svelte";
  import { addDays, formatDateTime } from "../lib/format";
  import type { Issued, KeyLimits } from "../lib/types";
  import Dialog from "./Dialog.svelte";
  import SecretView from "./SecretView.svelte";
  import Segmented from "./Segmented.svelte";

  let {
    name,
    limits,
    baseUrl,
    onclose,
    onrotated,
  }: { name: string; limits: KeyLimits; baseUrl: string; onclose: () => void; onrotated: () => void } = $props();

  const uid = Math.random().toString(36).slice(2);
  const overlapLabel = (days: number) => (days === 0 ? "now off" : days === 1 ? "1 day" : `${days} days`);
  const options = $derived(limits.rotation_overlaps.map((d) => ({ value: d, label: overlapLabel(d) })));
  let overlap = $state(untrack(() => (limits.rotation_overlaps.includes(7) ? 7 : (limits.rotation_overlaps[0] ?? 0))));
  let reason = $state("");
  let reasonError = $state("");
  let failure = $state("");
  let busy = $state(false);
  let issued: Issued | null = $state(null);
  let stored = $state(false);

  const until = $derived(overlap === 0 ? "" : formatDateTime(addDays(new Date(), overlap).toISOString()));

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    reasonError = reason.trim() ? "" : "A reason is required.";
    failure = "";
    if (reasonError) return;
    busy = true;
    try {
      issued = await api.rotateKey(name, overlap, reason.trim(), gateways.selected);
      onrotated();
    } catch (error) {
      failure = errorMessage(error);
    } finally {
      busy = false;
    }
  }

  function closed() {
    issued = null;
    stored = false;
    onclose();
  }
</script>

<Dialog title={issued ? `Key rotated: ${name}` : `Rotate ${name}`} narrow onclose={closed} canCancel={() => !issued || stored}>
  {#snippet children(close)}
    {#if issued}
      <SecretView
        {issued}
        {baseUrl}
        bind:stored
        done={() => {
          close();
          issued = null;
        }}
      />
    {:else}
      <form class="stack" novalidate onsubmit={submit}>
        <div>A new key is issued with the same name, models, budget and expiry. Old and new key count on <b>one</b> budget.</div>
        <div class="field">
          <span class="label strong" aria-hidden="true">Old key keeps working for</span>
          <Segmented label="Old key keeps working for" {options} bind:value={overlap} />
          <span class="hint">
            {until ? `Until ${until}.` : "The old key stops working at once."} “Now off” is for a leaked key.
          </span>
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
          <button type="submit" class="primary" disabled={busy}>Rotate</button>
        </div>
      </form>
    {/if}
  {/snippet}
</Dialog>

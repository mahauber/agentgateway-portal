<script lang="ts">
  import { untrack } from "svelte";
  import { ApiError, errorMessage } from "../lib/api";
  import { channelOptions } from "../lib/mine";
  import Dialog from "./Dialog.svelte";

  let {
    name,
    current,
    offered,
    save,
    onclose,
    onsaved,
    onconflict,
  }: {
    name: string;
    current: string;
    offered: string[];
    save: (channel: string, reason: string) => Promise<unknown>;
    onclose: () => void;
    onsaved: () => void;
    onconflict: () => void;
  } = $props();

  const uid = Math.random().toString(36).slice(2);
  const channels = untrack(() => channelOptions(offered, current));
  let channel = $state(untrack(() => current));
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
      await save(channel, reason.trim());
      close();
      onsaved();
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

<Dialog title={`Alerts of ${name}`} narrow {onclose}>
  {#snippet children(close)}
    <form class="stack" novalidate onsubmit={(e) => submit(e, close)}>
      <div class="field">
        <label class="label strong" for="channel-{uid}">Alert channel</label>
        <select id="channel-{uid}" class="input" bind:value={channel} aria-describedby="channel-hint-{uid}">
          <option value="">None</option>
          {#each channels as c (c)}<option value={c}>{c}</option>{/each}
        </select>
        <span id="channel-hint-{uid}" class="hint">
          {channel
            ? "Budget thresholds, the expiry and the end of a rotation's overlap, each once a month"
            : "No alerts for this key"}
        </span>
      </div>
      <div class="field">
        <label class="label strong" for="reason-{uid}">Reason</label>
        <input
          id="reason-{uid}"
          class="input"
          bind:value={reason}
          aria-invalid={reasonError ? "true" : undefined}
          aria-describedby="reason-error-{uid}"
        />
        <span id="reason-error-{uid}" class="error-text">{reasonError}</span>
      </div>
      {#if failure}<div class="card alert" role="alert">{failure}</div>{/if}
      <div class="actions">
        <button type="button" class="btn" onclick={close}>Cancel</button>
        <button type="submit" class="primary" disabled={busy || channel === current}>Save</button>
      </div>
    </form>
  {/snippet}
</Dialog>

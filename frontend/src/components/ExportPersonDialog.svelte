<script lang="ts">
  import { api, errorMessage } from "../lib/api";
  import { checkReason } from "../lib/people";
  import { saveFile } from "../lib/save";
  import type { PersonIds } from "../lib/types";
  import Dialog from "./Dialog.svelte";
  import PersonIdList from "./PersonIdList.svelte";

  let { ids, onclose, ondone }: { ids: PersonIds; onclose: () => void; ondone: (file: string) => void } = $props();

  const uid = Math.random().toString(36).slice(2);
  let reason = $state("");
  let reasonError = $state("");
  let failure = $state("");
  let busy = $state(false);

  async function submit(event: SubmitEvent, close: () => void) {
    event.preventDefault();
    reasonError = checkReason(reason, ids);
    failure = "";
    if (reasonError) return;
    busy = true;
    try {
      const { file, name } = await api.exportPerson(ids, reason.trim());
      saveFile(file, name);
      close();
      ondone(name);
    } catch (error) {
      failure = errorMessage(error);
    } finally {
      busy = false;
    }
  }
</script>

<Dialog title="Download data" narrow {onclose} canCancel={() => !busy}>
  {#snippet children(close)}
    <form class="stack" novalidate onsubmit={(e) => submit(e, close)}>
      <div>
        One JSON file with what the portal holds under these ids. Read it, and its <b>notes</b>, before you hand it over: a
        wrong id gives the person someone else's data.
      </div>
      <PersonIdList {ids} />
      <div class="field">
        <label class="label strong" for="reason-{uid}">Reason</label>
        <input
          id="reason-{uid}"
          class="input"
          autocomplete="off"
          maxlength="500"
          bind:value={reason}
          aria-invalid={reasonError ? "true" : undefined}
          aria-describedby="reason-hint-{uid}"
        />
        <span id="reason-hint-{uid}" class={reasonError ? "error-text" : "hint"}>
          {reasonError || "Recorded with your name. Name your case, not the person, for example “Case 2026-114”."}
        </span>
      </div>
      {#if failure}<div class="card alert" role="alert">{failure}</div>{/if}
      <div class="actions">
        <button type="button" class="btn" disabled={busy} onclick={close}>Cancel</button>
        <button type="submit" class="primary" disabled={busy}>{busy ? "Preparing the file…" : "Download"}</button>
      </div>
    </form>
  {/snippet}
</Dialog>

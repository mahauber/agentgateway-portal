<script lang="ts">
  import { untrack } from "svelte";
  import { ApiError, api, errorMessage } from "../lib/api";
  import { gateways } from "../lib/gateways.svelte";
  import { formOf, type KeyForm, type KeyFormErrors, toPatch, validate } from "../lib/keyform";
  import type { Key, KeyLimits } from "../lib/types";
  import Dialog from "./Dialog.svelte";
  import KeyFields from "./KeyFields.svelte";

  let {
    keyData,
    etag,
    limits,
    listener,
    costCenters,
    onclose,
    onsaved,
    onconflict,
  }: {
    keyData: Key;
    etag: string;
    limits: KeyLimits;
    listener: string;
    costCenters: string[];
    onclose: () => void;
    onsaved: () => void;
    onconflict: () => void;
  } = $props();

  const now = new Date();
  const uid = Math.random().toString(36).slice(2);
  let form: KeyForm = $state(untrack(() => formOf(keyData, limits)));
  let reason = $state("");
  let errors: KeyFormErrors = $state({});
  let reasonError = $state("");
  let models: string[] = $state([]);
  let failure = $state("");
  let busy = $state(false);

  api.models(gateways.selected).then(
    (list) => (models = list.map((m) => m.name)),
    () => (models = []),
  );

  async function submit(event: SubmitEvent, close: () => void) {
    event.preventDefault();
    errors = validate(form, now, limits, false, formOf(keyData).expires);
    reasonError = reason.trim() ? "" : "A reason is required.";
    failure = "";
    if (Object.keys(errors).length || reasonError) return;
    const patch = toPatch(form, keyData, reason);
    if (!patch) {
      failure = "Nothing changed.";
      return;
    }
    busy = true;
    try {
      await api.updateKey(keyData.name, etag, patch, gateways.selected);
      onsaved();
      close();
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

<Dialog title={`Edit ${keyData.name}`} drawer {onclose}>
  {#snippet children(close)}
    <form class="stack" novalidate onsubmit={(e) => submit(e, close)}>
      <KeyFields
        bind:form
        {errors}
        {models}
        {costCenters}
        {limits}
        {listener}
        {now}
        isNew={false}
        beyond={keyData.beyond_max_lifetime && form.expires === formOf(keyData).expires}
      />
      <div class="field">
        <label class="label strong" for="reason-{uid}">Reason</label>
        <input
          id="reason-{uid}"
          class="input"
          bind:value={reason}
          aria-invalid={reasonError ? "true" : undefined}
          aria-describedby="reason-hint-{uid}"
        />
        <span id="reason-hint-{uid}" class="hint">
          {#if reasonError}<span class="error-text">{reasonError}</span>{:else}Kept in the revisions and the audit log{/if}
        </span>
      </div>
      {#if failure}<div class="card alert" role="alert">{failure}</div>{/if}
      <div class="actions">
        <button type="button" class="btn" onclick={close}>Cancel</button>
        <button type="submit" class="primary" disabled={busy}>Save</button>
      </div>
    </form>
  {/snippet}
</Dialog>

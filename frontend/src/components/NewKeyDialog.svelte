<script lang="ts">
  import { untrack } from "svelte";
  import { api, errorMessage } from "../lib/api";
  import { gateways } from "../lib/gateways.svelte";
  import { emptyForm, ownerForm, type KeyForm, type KeyFormErrors, toNewKey, validate } from "../lib/keyform";
  import type { Issued, KeyLimits } from "../lib/types";
  import Dialog from "./Dialog.svelte";
  import KeyFields from "./KeyFields.svelte";
  import SecretView from "./SecretView.svelte";

  let {
    limits,
    listener,
    costCenters,
    baseUrl,
    onclose,
    oncreated,
  }: {
    limits: KeyLimits;
    listener: string;
    costCenters: string[];
    baseUrl: string;
    onclose: () => void;
    oncreated: () => void;
  } = $props();

  const now = new Date();
  let form: KeyForm = $state(untrack(() => emptyForm(now, limits)));
  let errors: KeyFormErrors = $state({});
  let models: string[] = $state([]);
  let modelsError = $state("");
  let failure = $state("");
  let busy = $state(false);
  let issued: Issued | null = $state(null);
  let stored = $state(false);

  api.models(gateways.selected).then(
    (list) => (models = list.map((m) => m.name)),
    (error) => (modelsError = errorMessage(error)),
  );

  api.me().then(
    (me) => {
      if (me.contact && !form.ownerAddress && form.ownerKind === "person") form = { ...form, ...ownerForm(me.contact) };
    },
    () => {},
  );

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    errors = validate(form, now, limits, true);
    failure = "";
    if (Object.keys(errors).length) return;
    busy = true;
    try {
      issued = await api.createKey(toNewKey(form), gateways.selected);
      oncreated();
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

<Dialog
  title={issued ? `Key created: ${issued.key.name}` : "New virtual key"}
  drawer
  onclose={closed}
  canCancel={() => !issued || stored}
>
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
        <KeyFields bind:form {errors} {models} {costCenters} {limits} {listener} {now} isNew />
        {#if modelsError}<p class="error-text" role="alert">The models could not be loaded: {modelsError}</p>{/if}
        {#if failure}<div class="card alert" role="alert">{failure}</div>{/if}
        <div class="actions">
          <button type="button" class="btn" onclick={close}>Cancel</button>
          <button type="submit" class="primary" disabled={busy}>Create key</button>
        </div>
      </form>
    {/if}
  {/snippet}
</Dialog>

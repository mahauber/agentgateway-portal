<script lang="ts">
  import { untrack } from "svelte";
  import { api, errorMessage } from "../lib/api";
  import { gatewayLabel, keyHref } from "../lib/gateways";
  import { gateways } from "../lib/gateways.svelte";
  import { keyPath } from "../lib/links";
  import {
    blockerText,
    CONFIRM_WORD,
    changeLines,
    checkReason,
    differentNames,
    isEmpty,
    leaveOut,
    leftLines,
    namesById,
    quoted,
    refsOf,
  } from "../lib/people";
  import { Resource } from "../lib/resource.svelte";
  import type { Erasure, ErasureActions, ErasurePreview, PersonIds } from "../lib/types";
  import Dialog from "./Dialog.svelte";
  import PersonIdList from "./PersonIdList.svelte";
  import Status from "./Status.svelte";

  let {
    ids,
    onclose,
    onids,
    onstarted,
  }: {
    ids: PersonIds;
    onclose: () => void;
    onids: (next: PersonIds) => void;
    onstarted: (erasure: Erasure) => void;
  } = $props();

  const uid = Math.random().toString(36).slice(2);
  const preview = new Resource<ErasurePreview>();
  let actions: ErasureActions = $state("keep");
  let reason = $state("");
  let confirm = $state("");
  let reasonError = $state("");
  let failure = $state("");
  let busy = $state(false);

  const load = () => preview.load(() => api.previewErasure(ids, actions));
  $effect(() => {
    ids;
    actions;
    untrack(load);
  });

  const data = $derived(preview.data);
  const unknown = $derived(data ? refsOf({ ...data.unknown, names: [] }) : []);
  const changes = $derived(changeLines(data?.counts ?? {}));
  const left = $derived(leftLines(data?.left ?? {}));
  const different = $derived(differentNames(data?.names.flatMap((n) => n.names) ?? []));
  const settled = $derived(!preview.error && data?.blocked.length === 0 && unknown.length === 0);
  const ready = $derived(settled && !preview.loading);
  const confirmed = $derived(confirm.trim().toLowerCase() === CONFIRM_WORD);

  function leaveUnknownOut(found: ErasurePreview, close: () => void) {
    const next = leaveOut(ids, { ...found.unknown, names: [] });
    onids(next);
    if (isEmpty(next)) close();
  }

  async function submit(event: SubmitEvent, close: () => void) {
    event.preventDefault();
    reasonError = checkReason(reason, ids, data?.names);
    failure = "";
    if (reasonError || !confirmed || !ready || busy) return;
    busy = true;
    try {
      const { erasure } = await api.startErasure(ids, actions, reason.trim());
      close();
      onstarted(erasure);
    } catch (error) {
      failure = errorMessage(error);
      confirm = "";
      load();
    } finally {
      busy = false;
    }
  }
</script>

<Dialog title="Erase a person" {onclose} canCancel={() => !busy}>
  {#snippet children(close)}
    <form class="stack" novalidate onsubmit={(e) => submit(e, close)}>
      {#if different.length}
        <div class="card alert" role="alert">
          <strong>Different names stand with these ids: {quoted(different)}.</strong>
          <span
            >Are they the same person? One id may be a colleague's, or the e-mail address was given on. Cancel and take it out
            if you are not sure.</span
          >
        </div>
      {/if}
      <PersonIdList {ids} names={data ? namesById(data.names) : undefined} />

      <fieldset class="field">
        <legend class="label strong">What the person did as an admin or a key's owner</legend>
        <label class="choice">
          <input type="radio" name="actions-{uid}" value="keep" bind:group={actions} disabled={busy} />
          <span>Keep the name in the audit log until its retention ends</span>
        </label>
        <label class="choice">
          <input type="radio" name="actions-{uid}" value="replace" bind:group={actions} disabled={busy} />
          <span>Replace it there too. The audit log then no longer says who did it</span>
        </label>
      </fieldset>

      <Status loading={preview.loading} error={preview.error} hasData={data !== null} what="The preview" />

      {#if data && !preview.error}
        {#if unknown.length}
          <div class="card alert" role="alert">
            <strong>These ids match nothing the portal holds.</strong>
            <ul>
              {#each unknown as ref (`${ref.kind} ${ref.value} ${ref.issuer}`)}<li class="mono">{ref.value}</li>{/each}
            </ul>
            <span>A typing error? An ordinary word would be removed from other people's texts.</span>
            <div><button type="button" class="btn" onclick={() => leaveUnknownOut(data, close)}>Leave them out</button></div>
          </div>
        {/if}

        {#if data.blocked.length}
          <div class="card alert" role="alert">
            <strong>Settle this first. Give a key another owner or revoke it, decline a request.</strong>
            <ul>
              {#each data.blocked as b (`${b.code} ${b.gateway} ${b.key ?? b.request}`)}
                <li>
                  <a href={keyHref(b.key ? keyPath(b.key) : "/budgets", b.gateway)} target="_blank">{blockerText(b)}</a
                  >{#if gateways.several}<span class="small">{" "}on {gatewayLabel(gateways.list, b.gateway)}</span>{/if}
                </li>
              {/each}
            </ul>
            <div><button type="button" class="btn" onclick={load}>Check again</button></div>
          </div>
        {/if}

        <section aria-labelledby="changes-{uid}">
          <h3 id="changes-{uid}">What changes</h3>
          {#if changes.length}
            <p>
              A random id takes the person's place in the calls and sums, the word “erased” everywhere else. Costs and calls
              stay. After 24 hours the single calls are deleted.
            </p>
            <ul class="lines">
              {#each changes as line (line)}<li>{line}</li>{/each}
            </ul>
          {:else}
            <p>Nothing: the portal found no data it may change.</p>
          {/if}
        </section>

        {#if data.by_address.length}
          <section aria-labelledby="address-{uid}">
            <h3 id="address-{uid}">Look at these keys</h3>
            <p>
              Only the e-mail address, or a spelling you confirmed, leads to them. If one belongs to someone else, cancel and
              take the address or the spelling out.
            </p>
            <ul class="lines">
              {#each data.by_address as k (`${k.gateway}/${k.key}`)}
                <li>
                  <a href={keyHref(keyPath(k.key), k.gateway)} target="_blank">{k.key}</a
                  >{#if gateways.several}<span class="small">{" "}on {gatewayLabel(gateways.list, k.gateway)}</span>{/if}
                </li>
              {/each}
            </ul>
          </section>
        {/if}

        {#if left.length}
          <section aria-labelledby="left-{uid}">
            <h3 id="left-{uid}">What stays</h3>
            <dl>
              {#each left as l (l.code)}
                <div><dt>{l.text}</dt><dd>{l.why}</dd></div>
              {/each}
            </dl>
          </section>
        {/if}

        {#if settled}
          <div class="card notice">
            <strong>This is final.</strong>
            <span
              >Nothing in the portal brings the person back. Remove their access at the identity provider first, or their
              next call starts a new history. A restored backup brings the old one back.</span
            >
          </div>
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
              {reasonError ||
                "It stays after the erasure and must not name the person. Name your case, for example “Case 2026-114”."}
            </span>
          </div>
          <div class="field">
            <label class="label strong" for="confirm-{uid}">Type “{CONFIRM_WORD}” to confirm</label>
            <input id="confirm-{uid}" class="input mono" autocomplete="off" spellcheck="false" bind:value={confirm} />
          </div>
        {/if}
      {/if}

      {#if failure}<div class="card alert" role="alert">{failure}</div>{/if}
      <div class="actions">
        <button type="button" class="btn" disabled={busy} onclick={close}>Cancel</button>
        <button type="submit" class="danger" disabled={!ready || !confirmed || busy}>Erase for good</button>
      </div>
    </form>
  {/snippet}
</Dialog>

<style>
  fieldset {
    margin: 0;
    padding: 0;
    border: 0;
    gap: 8px;
  }

  legend {
    padding: 0 0 4px;
  }

  .choice {
    display: flex;
    align-items: flex-start;
    gap: 8px;
    cursor: pointer;
  }

  .choice input {
    flex: none;
    width: 16px;
    height: 16px;
    margin: 3px 0 0;
    accent-color: var(--primary);
  }

  section {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  p {
    margin: 0;
    color: var(--muted);
  }

  ul {
    margin: 0;
    padding-left: 20px;
    overflow-wrap: anywhere;
  }

  .lines {
    columns: 2;
    column-gap: 24px;
  }

  .lines li {
    break-inside: avoid;
  }

  dl {
    display: flex;
    flex-direction: column;
    gap: 8px;
    margin: 0;
  }

  dd {
    margin: 0;
    color: var(--muted);
    font-size: 13px;
  }

  @media (max-width: 560px) {
    .lines {
      columns: 1;
    }
  }
</style>

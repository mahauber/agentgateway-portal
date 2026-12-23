<script lang="ts">
  import Download from "@lucide/svelte/icons/download";
  import Eraser from "@lucide/svelte/icons/eraser";
  import RefreshCw from "@lucide/svelte/icons/refresh-cw";
  import Search from "@lucide/svelte/icons/search";
  import ErasePersonDialog from "../components/ErasePersonDialog.svelte";
  import ErasureList from "../components/ErasureList.svelte";
  import ExportPersonDialog from "../components/ExportPersonDialog.svelte";
  import PersonIdList from "../components/PersonIdList.svelte";
  import Status from "../components/Status.svelte";
  import type { Access } from "../lib/access";
  import { api } from "../lib/api";
  import { personalDataDocs } from "../lib/links";
  import {
    type Candidate,
    candidateKey,
    checkId,
    differentNames,
    groupFound,
    hasName,
    holds,
    type IdKind,
    isEmpty,
    KIND_LABELS,
    MAX_SEARCH,
    MIN_SEARCH,
    noIds,
    quoted,
    sharesName,
    withId,
    withName,
    withoutId,
    withoutName,
  } from "../lib/people";
  import { Resource } from "../lib/resource.svelte";
  import type { Erasure, PeopleFound, PersonIds } from "../lib/types";

  let { access }: { access: Access } = $props();

  const VALUE_LABELS = { journal_id: "Id in the calls", sign_in: "Subject", email: "Address", name: "Spelling" };

  let now = $state(new Date());
  const erasures = new Resource<{ erasures: Erasure[] }>();
  const found = new Resource<PeopleFound>();
  let text = $state("");
  let searched = $state(false);
  let searchError = $state("");
  let ids: PersonIds = $state.raw(noIds());
  let carried = $state(false);
  let open: "export" | "erase" | "" = $state("");
  let notice = $state("");
  let randomId = $state("");

  let kind: IdKind | "name" = $state("journal_id");
  let value = $state("");
  let issuer = $state("");
  let addError = $state("");

  const nothing = $derived(isEmpty(ids) && ids.names.length === 0);
  const groups = $derived(found.data ? groupFound(found.data) : []);
  const issuers = $derived([...new Set(found.data?.sign_ins.map((s) => s.issuer) ?? [])]);

  function reload() {
    now = new Date();
    erasures.load(() => api.erasures());
  }
  reload();

  function search(event: SubmitEvent) {
    event.preventDefault();
    const wanted = text.trim();
    searchError = wanted.length < MIN_SEARCH ? `Enter at least ${MIN_SEARCH} characters.` : "";
    if (searchError) return;
    searched = true;
    carried = !nothing;
    found.data = null;
    found.load(() => api.searchPeople(wanted));
  }

  function tick(c: Candidate, on: boolean) {
    ids = on ? withId(ids, c) : withoutId(ids, c);
  }

  function add(event: SubmitEvent) {
    event.preventDefault();
    const wanted = value.trim();
    if (kind === "name") {
      addError = wanted.length < 2 ? "Enter at least two characters." : "";
      if (!addError) ids = withName(ids, wanted);
    } else {
      const ref = { kind, value: wanted, issuer: kind === "sign_in" ? issuer.trim() : "" };
      addError = checkId(ref);
      if (!addError) ids = withId(ids, ref);
    }
    if (!addError) value = "";
  }

  function show(message: string, id = "") {
    notice = message;
    randomId = id;
  }

  function empty() {
    ids = noIds();
    carried = false;
  }

  function downloaded(file: string) {
    empty();
    show(`${file} was downloaded. Read it before you hand it over. The confirmed ids are emptied for the next person.`);
  }

  function started(erasure: Erasure) {
    empty();
    text = "";
    searched = false;
    found.data = null;
    if (erasure.erased_id)
      show("The erasure has started. Note the random id in your case now, it is not shown again:", erasure.erased_id);
    else show("The erasure has started. The random id is not shown, because the record carries your name.");
    reload();
    scrollTo(0, 0);
  }
</script>

<div class="titlerow">
  <div>
    <h1>Personal data</h1>
    <div class="sub">
      {access.write ? "Find what the portal holds about a person, hand it over or erase it" : "The erasures of people that admins started"} ·
      <a href={personalDataDocs()} target="_blank" rel="noopener noreferrer">How it works</a>
    </div>
  </div>
</div>

{#if notice}
  <div class="card notice" role="status">
    <span>{notice}</span>
    {#if randomId}<code class="random">{randomId}</code>{/if}
  </div>
{/if}

{#if access.write}
  <section class="card titled" aria-labelledby="find">
    <h2 id="find" class="card-head">Find the person</h2>
    <div class="card-body">
      <form class="toolbar" novalidate onsubmit={search}>
        <div class="search">
          <Search size={14} />
          <input
            class="input"
            type="search"
            autocomplete="off"
            spellcheck="false"
            maxlength={MAX_SEARCH}
            aria-label="Name, e-mail address or id"
            placeholder="Name, e-mail address or id"
            aria-invalid={searchError ? "true" : undefined}
            aria-describedby="search-hint"
            bind:value={text}
          />
        </div>
        <button type="submit" class="btn" disabled={searched && found.loading}>Search</button>
        <span id="search-hint" class="error-text">{searchError}</span>
      </form>

      {#if carried && !nothing}
        <div class="card notice carried" role="status">
          <span
            ><strong>Ids or names from before this search are still confirmed.</strong> What you tick now is added to them. Is it
            another person?</span
          >
          <button type="button" class="btn" onclick={empty}>Empty the confirmed ids</button>
        </div>
      {/if}
      {#if searched}
        <Status loading={found.loading} error={found.error} hasData={found.data !== null} what="The search" />
        {#if found.data}
          {#if groups.length === 0}
            <p class="none">Nothing found. Try another spelling, or add an id from your directory below.</p>
          {:else}
            <p class="none">
              The search only proposes. <strong>Two people can share a name.</strong> Compare with your directory and tick
              only what is this person's.{#if found.data.truncated}{" "}There is more than is shown here: search for
                something more precise.{/if}
            </p>
            {#each groups as group, i (candidateKey(group.candidates[0]))}
              <fieldset class="group">
                <legend>
                  {group.names[0] ?? "Without a name"}
                  {#if sharesName(group, groups)}<span class="chip tone-warn">Same name as another group</span>{/if}
                  {#if differentNames(group.names).length}<span class="chip tone-warn">Different names: one person?</span>{/if}
                </legend>
                {#each group.candidates as c (candidateKey(c))}
                  <label class="candidate">
                    <input type="checkbox" checked={holds(ids, c)} onchange={(e) => tick(c, e.currentTarget.checked)} />
                    <span class="kind">{KIND_LABELS[c.kind]}</span>
                    <span class="what">
                      <span class="mono">{c.value}</span>
                      <span class="small"
                        >{[quoted(c.names), c.issuer && `at ${c.issuer}`, c.detail].filter(Boolean).join(" · ")}</span
                      >
                    </span>
                  </label>
                {/each}
                {#if group.names.length}
                  <div class="names" role="group" aria-labelledby="names-{i}">
                    <span id="names-{i}" class="small">Spellings that are this person's name</span>
                    <div class="checks">
                      {#each group.names as name (name)}
                        <label class="check">
                          <input
                            type="checkbox"
                            checked={hasName(ids, name)}
                            onchange={(e) => (ids = e.currentTarget.checked ? withName(ids, name) : withoutName(ids, name))}
                          />{name}
                        </label>
                      {/each}
                    </div>
                  </div>
                {/if}
              </fieldset>
            {/each}
          {/if}
        {/if}
      {/if}
    </div>
  </section>

  <section class="card titled" aria-labelledby="confirmed">
    <h2 id="confirmed" class="card-head">Confirmed ids</h2>
    <div class="card-body">
      {#if nothing}
        <p class="none">Nothing confirmed yet. Tick what the search found, or add an id by hand.</p>
      {:else}
        <PersonIdList {ids} onchange={(next) => (ids = next)} />
      {/if}
      <form class="row" novalidate onsubmit={add}>
        <div class="field">
          <label class="label" for="add-kind">Add by hand</label>
          <select id="add-kind" class="input" bind:value={kind} onchange={() => (addError = "")}>
            <option value="journal_id">Journal id</option>
            <option value="sign_in">Sign-in</option>
            <option value="email">E-mail address</option>
            <option value="name">Spelling of the name</option>
          </select>
        </div>
        <div class="field grow">
          <label class="label" for="add-value">{VALUE_LABELS[kind]}</label>
          <input
            id="add-value"
            class="input"
            autocomplete="off"
            spellcheck="false"
            maxlength="512"
            bind:value
            aria-invalid={addError ? "true" : undefined}
            aria-describedby="add-hint"
          />
        </div>
        {#if kind === "sign_in"}
          <div class="field grow">
            <label class="label" for="add-issuer">Issuer</label>
            <input
              id="add-issuer"
              class="input"
              autocomplete="off"
              spellcheck="false"
              list="add-issuers"
              placeholder="https://"
              bind:value={issuer}
            />
            <datalist id="add-issuers">{#each issuers as i (i)}<option value={i}></option>{/each}</datalist>
          </div>
        {/if}
        <button type="submit" class="btn">Add</button>
      </form>
      <span id="add-hint" class={addError ? "error-text" : "hint"}>
        {addError ||
          "A key's owner who is recorded only with an e-mail address counts as this person if the name beside it is one of theirs. The names of the confirmed ids count by themselves; confirm other spellings."}
      </span>
      <div class="actions">
        <button type="button" class="btn" disabled={isEmpty(ids)} onclick={() => (open = "export")}
          ><Download size={16} />Download data</button
        >
        <button type="button" class="btn bad" disabled={isEmpty(ids)} onclick={() => (open = "erase")}
          ><Eraser size={16} />Erase…</button
        >
      </div>
    </div>
  </section>
{/if}

<section class="card titled" aria-labelledby="erasures">
  <div class="card-head">
    <h2 id="erasures">Erasures</h2>
    <button type="button" class="btn icon" aria-label="Refresh the erasures" disabled={erasures.loading} onclick={reload}
      ><RefreshCw size={16} /></button
    >
  </div>
  {#if erasures.error || !erasures.data}
    <div class="card-body">
      <Status loading={erasures.loading} error={erasures.error} hasData={erasures.data !== null} what="The erasures" />
    </div>
  {/if}
  {#if erasures.data}<ErasureList erasures={erasures.data.erasures} {now} />{/if}
</section>

{#if open === "export"}
  <ExportPersonDialog
    {ids}
    onclose={() => (open = "")}
    ondone={downloaded}
  />
{:else if open === "erase"}
  <ErasePersonDialog {ids} onclose={() => (open = "")} onids={(next) => (ids = next)} onstarted={started} />
{/if}

<style>
  .none {
    margin: 0;
  }

  .carried {
    flex-direction: row;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    padding: 12px 16px;
  }

  .carried span {
    flex: 1 1 280px;
  }

  .card-head h2 {
    font-size: 16px;
  }

  .random {
    overflow-wrap: anywhere;
    font-size: 14px;
  }

  .group {
    display: flex;
    flex-direction: column;
    margin: 0;
    padding: 0 0 8px;
    border: 1px solid var(--line);
    border-radius: var(--radius);
    min-width: 0;
  }

  legend {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 8px;
    margin-left: 12px;
    padding: 0 6px;
    font-weight: 600;
  }

  .candidate {
    display: grid;
    grid-template-columns: 16px 120px 1fr;
    align-items: baseline;
    gap: 4px 12px;
    padding: 8px 16px;
    cursor: pointer;
  }

  .candidate input {
    align-self: start;
    width: 16px;
    height: 16px;
    margin: 3px 0 0;
    accent-color: var(--primary);
  }

  .kind {
    color: var(--muted);
    font-size: 13px;
  }

  .what {
    display: flex;
    flex-wrap: wrap;
    gap: 0 12px;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .names {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 8px 12px;
    margin-top: 4px;
    padding: 10px 16px 4px;
    border-top: 1px solid var(--line);
  }

  @media (hover: hover) {
    .candidate:hover {
      background: var(--hover);
    }
  }

  @media (max-width: 560px) {
    .candidate {
      grid-template-columns: 16px 1fr;
    }

    .what {
      grid-column: 2;
      flex-direction: column;
    }

    .row .field,
    .row .btn {
      flex: 1 1 100%;
    }
  }
</style>

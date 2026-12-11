<script lang="ts">
  import Bar from "../components/Bar.svelte";
  import GatewayLine from "../components/GatewayLine.svelte";
  import NewKeyDialog from "../components/NewKeyDialog.svelte";
  import Status from "../components/Status.svelte";
  import Tone from "../components/Tone.svelte";
  import { api } from "../lib/api";
  import { formatDate, formatRecent, monthLabel, monthOf } from "../lib/format";
  import {
    attention,
    distinct,
    filterKeys,
    oldGeneration,
    removalDate,
    STATUSES,
    spendKnown,
    statusLabel,
    statusTone,
  } from "../lib/keys";
  import { keyPath } from "../lib/links";
  import { formatEuro, sumAmounts } from "../lib/money";
  import { Resource } from "../lib/resource.svelte";
  import { router } from "../lib/router.svelte";
  import type { Gateway, Key, KeyList, Model } from "../lib/types";

  const now = new Date();
  const list = new Resource<KeyList>();
  const gateway = new Resource<Gateway>();
  const models = new Resource<Model[]>();
  list.load(() => api.keys());
  gateway.load(() => api.gateway());

  let creating = $state(false);

  const keys = $derived(list.data?.keys ?? []);
  const empty = $derived(list.data !== null && keys.length === 0);
  const filter = $derived({
    status: router.param("status"),
    costCenter: router.param("cost_center"),
    model: router.param("model"),
    search: router.param("q"),
  });
  const shown = $derived(filterKeys(keys, filter));
  const notes = $derived(attention(keys, now));
  const costCenters = $derived(distinct(keys.map((k) => k.cost_center)));
  const modelNames = $derived(distinct(keys.flatMap((k) => k.models)));
  const spend = $derived(
    keys.every(spendKnown) ? formatEuro(sumAmounts(keys.map((k) => k.spend_month ?? "0"))) : "not available",
  );
  const baseUrl = $derived(gateway.data?.base_url || "https://<your gateway>/v1");

  $effect(() => {
    if (empty && !models.data && !models.error) models.load(() => api.models());
  });

  function expiresText(key: Key): { main: string; extra: string } {
    const old = oldGeneration(key);
    if (key.status === "rotating" && old) {
      return { main: `old ${formatDate(old.expires)}`, extra: key.expires ? `new ${formatDate(key.expires)}` : "" };
    }
    const main = key.expires ? formatDate(key.expires) : "–";
    if (key.status === "expired" && list.data) {
      const removal = removalDate(key, list.data.limits.remove_after_days);
      return { main, extra: removal ? `removed ${formatDate(removal).replace(/ \d{4}$/, "")}` : "" };
    }
    return { main, extra: "" };
  }

  function cardLine(key: Key): string {
    const old = oldGeneration(key);
    const until =
      key.status === "rotating" && old
        ? `old key until ${formatDate(old.expires).replace(/ \d{4}$/, "")}`
        : key.expires
          ? `until ${formatDate(key.expires)}`
          : "";
    return [key.cost_center || "–", formatEuro(key.monthly_budget), until].filter(Boolean).join(" · ");
  }

  function set(name: string, value: string) {
    router.update({ [name]: value });
  }
</script>

<div class="titlerow">
  <div>
    <h1 class="phone-sr">Virtual keys</h1>
    {#if list.data}
      <div class="sub desktop-only">
        {#if empty}
          No keys in <code>{list.data.namespace}</code> yet
        {:else}
          {keys.length} {keys.length === 1 ? "key" : "keys"} in <code>{list.data.namespace}</code> · {monthLabel(
            monthOf(now),
          )} · spend {spend}
        {/if}
      </div>
    {/if}
  </div>
  {#if list.data}
    <button type="button" class="primary desktop-only" onclick={() => (creating = true)}>+ New key</button>
  {/if}
</div>

<Status loading={list.loading} error={list.error} hasData={list.data !== null} what="The keys" />

{#if empty}
  <section class="card empty" aria-labelledby="first-key">
    <svg viewBox="0 0 24 24" aria-hidden="true">
      <path
        d="M12.65 10A6 6 0 1 0 12.65 14H17v4h4v-4h2v-4H12.65zM7 14a2 2 0 1 1 0-4 2 2 0 0 1 0 4z"
        fill="currentColor"
      />
    </svg>
    <h2 id="first-key">Issue the first key</h2>
    <p class="muted intro">
      A virtual key lets a tool that cannot sign in through your identity provider call models at the gateway. It has
      its own models, monthly budget and expiry date. You see the key once; the gateway stores only its hash.
    </p>
    <button type="button" class="primary" onclick={() => (creating = true)}>+ New key</button>
  </section>
  <section class="card" aria-labelledby="gateway-check">
    <h2 id="gateway-check">Gateway check</h2>
    <Status loading={gateway.loading} error={gateway.error} hasData={gateway.data !== null} what="The gateway check" />
    {#if gateway.data}
      {@const g = gateway.data}
      <div class="okline">
        <span class={g.accepted ? "tone-ok" : "tone-bad"} aria-hidden="true">●</span>
        Policy <code>{g.policy}</code>
        {g.accepted ? "found and accepted" : "not accepted"}, selects Secrets with <code>{g.selector}</code>
        {#if !g.accepted && g.message}: {g.message}{/if}
      </div>
      <div class="okline">
        <span class={g.budget_descriptor ? "tone-ok" : "tone-bad"} aria-hidden="true">●</span>
        {#if g.budget_descriptor}
          Rate limit descriptor <code>{g.budget_descriptor}</code> with a budget from
          <code>apiKey.monthly_budget_units</code>
        {:else}
          No rate limit descriptor with a budget; keys work, but their budgets are not enforced
        {/if}
      </div>
      {#each g.warnings ?? [] as warning (warning)}
        <div class="okline">
          <span class="tone-warn" aria-hidden="true">●</span>
          Route override: {warning}
        </div>
      {/each}
    {/if}
    {#if models.data}
      <div class="okline">
        <span class={models.data.length ? "tone-ok" : "tone-bad"} aria-hidden="true">●</span>
        {models.data.length}
        {models.data.length === 1 ? "model" : "models"} offered{models.data.length ? ":" : ""}
        <span class="chips">
          {#each models.data as m (m.name)}<span class="chip model">{m.name}</span>{/each}
        </span>
      </div>
    {/if}
  </section>
{:else if list.data}
  {#if notes.length}
    <section class="card notice attention desktop-only" aria-labelledby="attention">
      <h2 id="attention">Needs attention · {notes.length}</h2>
      {#each notes as note (note.name)}
        <div><b>{note.name}</b> {note.text}</div>
      {/each}
    </section>
    <section class="card notice compact phone-only" aria-labelledby="attention-phone">
      <b id="attention-phone">Needs attention · {notes.length}</b>
      <span class="small">{notes.map((n) => `${n.name} ${n.short}`).join(" · ")}</span>
    </section>
  {/if}

  <div class="row filters">
    <div class="field desktop-only">
      <label class="label" for="f-status">Status</label>
      <select id="f-status" class="input w170" value={filter.status} onchange={(e) => set("status", e.currentTarget.value)}>
        <option value="">All</option>
        {#each STATUSES as s (s)}<option value={s}>{statusLabel(s)}</option>{/each}
      </select>
    </div>
    <div class="field desktop-only">
      <label class="label" for="f-cc">Cost centre</label>
      <select id="f-cc" class="input w170" value={filter.costCenter} onchange={(e) => set("cost_center", e.currentTarget.value)}>
        <option value="">All</option>
        {#each costCenters as cc (cc)}<option value={cc}>{cc}</option>{/each}
      </select>
    </div>
    <div class="field desktop-only">
      <label class="label" for="f-model">Model</label>
      <select id="f-model" class="input w150" value={filter.model} onchange={(e) => set("model", e.currentTarget.value)}>
        <option value="">All</option>
        {#each modelNames as m (m)}<option value={m}>{m}</option>{/each}
      </select>
    </div>
    <div class="field grow">
      <label class="label phone-sr" for="f-search">Search</label>
      <input
        id="f-search"
        class="input"
        type="search"
        placeholder="Name or purpose"
        value={filter.search}
        oninput={(e) => set("q", e.currentTarget.value)}
      />
    </div>
  </div>

  {#if shown.length === 0}
    <p class="muted none">No key matches the filters.</p>
  {:else}
    <section class="card list desktop-only" aria-label="Keys">
      <div class="scroll">
        <table>
          <thead>
            <tr>
              <th>Name</th>
              <th>Status</th>
              <th>Cost centre</th>
              <th>Models</th>
              <th>Budget used this month</th>
              <th class="num">Budget</th>
              <th>Expires</th>
              <th>Last call</th>
            </tr>
          </thead>
          <tbody>
            {#each shown as key (key.name)}
              {@const exp = expiresText(key)}
              <tr>
                <td class="name">
                  <a href={keyPath(key.name)}>{key.name}</a>
                  {#if !key.managed && key.status !== "foreign"}<span class="chip">not from portal</span>{/if}
                </td>
                <td><Tone tone={statusTone(key.status)} label={statusLabel(key.status)} /></td>
                <td>{key.cost_center || "–"}</td>
                <td>
                  <span class="chips">
                    {#each key.models as m (m)}<span class="chip model">{m}</span>{/each}
                  </span>
                </td>
                <td>
                  {#if spendKnown(key)}<Bar percent={key.used_percent} />{:else}<span class="muted">not available</span>{/if}
                </td>
                <td class="num">{formatEuro(key.monthly_budget)}</td>
                <td class="nowrap">
                  {exp.main}{#if exp.extra}<br /><span class="small">{exp.extra}</span>{/if}
                </td>
                <td class="nowrap">{formatRecent(key.last_call, now)}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
      <div class="legend">
        <span>Bars: blue below 75 %, amber from 75 %, red from 90 %</span>
        <span>Spend from the journal, budget state from the rate limit service</span>
      </div>
    </section>

    <ul class="mcards phone-only" aria-label="Keys">
      {#each shown as key (key.name)}
        <li class="mcard">
          <div class="top">
            <a href={keyPath(key.name)}>{key.name}</a>
            <Tone tone={statusTone(key.status)} label={statusLabel(key.status)} />
          </div>
          {#if spendKnown(key)}<Bar percent={key.used_percent} />{:else}<span class="muted small">spend not available</span>{/if}
          <div class="small">{cardLine(key)}</div>
        </li>
      {/each}
    </ul>
  {/if}

  {#if gateway.data}
    <GatewayLine gateway={gateway.data} />
  {:else if gateway.error}
    <div class="okline" role="alert"><span class="tone-bad">●</span> Gateway check failed: {gateway.error}</div>
  {/if}
{/if}

{#if list.data}
  <button type="button" class="primary fab phone-only" onclick={() => (creating = true)}>+ New key</button>
{/if}

{#if creating && list.data}
  <NewKeyDialog
    limits={list.data.limits}
    listener={gateway.data?.listener ?? "?"}
    {costCenters}
    {baseUrl}
    onclose={() => (creating = false)}
    oncreated={() => list.load(() => api.keys())}
  />
{/if}

<style>
  .attention h2 {
    margin-bottom: 2px;
  }

  .compact {
    padding: 14px 16px;
    gap: 6px;
  }

  .w170 {
    width: 170px;
  }

  .w150 {
    width: 150px;
  }

  .name a {
    font-weight: 600;
    white-space: nowrap;
  }

  .name .chip {
    margin-left: 4px;
  }

  .legend {
    padding: 12px 12px 0;
  }

  .none {
    margin: 0;
  }

  .empty {
    align-items: center;
    text-align: center;
    padding: 56px 24px;
    gap: 16px;
  }

  .empty svg {
    width: 56px;
    height: 56px;
    color: var(--control);
  }

  .intro {
    max-width: 560px;
    margin: 0;
  }

  .mcards {
    display: flex;
    flex-direction: column;
    gap: 12px;
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .mcard {
    position: relative;
    background: var(--surface);
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 14px 16px;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .mcard .top {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 8px;
  }

  .mcard a {
    font-weight: 600;
    color: var(--text);
    text-decoration: none;
  }

  .mcard a::after {
    content: "";
    position: absolute;
    inset: 0;
    border-radius: 8px;
  }

  .mcard:has(a:focus-visible) {
    outline: 3px solid var(--blue);
    outline-offset: 2px;
  }

  .mcard a:focus-visible {
    outline: none;
  }

  .fab {
    position: fixed;
    right: 16px;
    bottom: 20px;
    border-radius: 16px;
    min-height: 56px;
    padding: 0 20px;
    box-shadow: 0 6px 16px rgba(0, 0, 0, 0.2);
  }

  @media (max-width: 560px) {
    .titlerow,
    .titlerow > div {
      display: contents;
    }

    .filters .field.grow {
      flex-basis: 100%;
    }
  }
</style>

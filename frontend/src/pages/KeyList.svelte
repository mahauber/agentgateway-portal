<script lang="ts">
  import CircleCheck from "@lucide/svelte/icons/circle-check";
  import CircleX from "@lucide/svelte/icons/circle-x";
  import KeyRound from "@lucide/svelte/icons/key-round";
  import Plus from "@lucide/svelte/icons/plus";
  import Search from "@lucide/svelte/icons/search";
  import TriangleAlert from "@lucide/svelte/icons/triangle-alert";
  import Bar from "../components/Bar.svelte";
  import GatewayLine from "../components/GatewayLine.svelte";
  import NewKeyDialog from "../components/NewKeyDialog.svelte";
  import SortHeader from "../components/SortHeader.svelte";
  import Status from "../components/Status.svelte";
  import Tone from "../components/Tone.svelte";
  import type { Access } from "../lib/access";
  import { api } from "../lib/api";
  import { formatDate, formatRecent, monthLabel, monthOf } from "../lib/format";
  import {
    attention,
    distinct,
    ended,
    filterKeys,
    modeShort,
    oldGeneration,
    ownerBinding,
    removalDate,
    STATUSES,
    spendKnown,
    spendSummary,
    statusLabel,
    statusTone,
  } from "../lib/keys";
  import { gateways } from "../lib/gateways.svelte";
  import { keyPath } from "../lib/links";
  import { contactDetail, contactLabel } from "../lib/metadata";
  import { amountOrder, compareAmounts, formatAmount } from "../lib/money";
  import { spentText } from "../lib/requests";
  import { Resource } from "../lib/resource.svelte";
  import { router } from "../lib/router.svelte";
  import { nextSort, parseSort, type SortKeys, sortParams, sortRows } from "../lib/sort";
  import type { Gateway, Key, KeyList, Model } from "../lib/types";

  let { access }: { access: Access } = $props();

  const now = new Date();
  const list = new Resource<KeyList>();
  const gateway = new Resource<Gateway>();
  const models = new Resource<Model[]>();
  const gw = gateways.selected;
  list.load(() => api.keys(gw));
  gateway.load(() => api.gateway(gw));

  let creating = $state(false);

  const keys = $derived(list.data?.keys ?? []);
  const live = $derived(keys.filter((k) => !ended(k)));
  const empty = $derived(list.data !== null && live.length === 0);
  const revokedSpend = $derived(compareAmounts(list.data?.revoked_spend_month ?? "0", "0") > 0);
  const filter = $derived({
    status: router.param("status"),
    costCenter: router.param("cost_center"),
    model: router.param("model"),
    search: router.param("q"),
    revoked: router.param("revoked") === "1",
  });
  const base = $derived(filter.revoked ? keys : live);
  const statuses = $derived(filter.revoked ? STATUSES : STATUSES.filter((s) => s !== "revoked" && s !== "removed"));
  const sortKeys: SortKeys<Key> = {
    name: (k) => k.name,
    status: (k) => statusLabel(k.status),
    cost_center: (k) => k.cost_center,
    models: (k) => k.models.join(", "),
    used: (k) => (spendKnown(k) ? k.used_percent : null),
    budget: (k) => (k.monthly_budget ? amountOrder(k.monthly_budget) : null),
    expires: (k) => k.expires,
    last_call: (k) => k.last_call,
  };
  const sort = $derived(parseSort(router.param("sort"), router.param("dir"), Object.keys(sortKeys)));
  const shown = $derived(sortRows(filterKeys(keys, filter), sort, sortKeys));
  const notes = $derived(attention(live, now, list.data?.limits.max_lifetime_days));
  const costCenters = $derived(distinct(base.map((k) => k.cost_center)));
  const modelNames = $derived(distinct(base.flatMap((k) => k.models)));
  const baseUrl = $derived(gateway.data?.base_url || "https://<your gateway>/v1");

  $effect(() => {
    if (empty && !models.data && !models.error) models.load(() => api.models(gw));
  });

  function expiresText(key: Key): { main: string; extra: string } {
    if (ended(key)) {
      const label = statusLabel(key.status).toLowerCase();
      return { main: key.revoked_at ? `${label} ${formatDate(key.revoked_at)}` : label, extra: "" };
    }
    const old = oldGeneration(key);
    if (key.status === "rotating" && old) {
      return { main: `old ${formatDate(old.expires)}`, extra: key.expires ? `new ${formatDate(key.expires)}` : "" };
    }
    const main = key.expires ? formatDate(key.expires) : "–";
    if (key.beyond_max_lifetime) return { main, extra: "beyond max lifetime" };
    if (key.status === "expired" && list.data) {
      const removal = removalDate(key, list.data.limits.remove_after_days);
      return { main, extra: removal ? `removed ${formatDate(removal).replace(/ \d{4}$/, "")}` : "" };
    }
    return { main, extra: "" };
  }

  function cardLine(key: Key): string {
    if (ended(key)) return [key.cost_center || "–", expiresText(key).main].join(" · ");
    const owner = key.owner ? contactLabel(key.owner) : "";
    const old = oldGeneration(key);
    const until =
      key.status === "rotating" && old
        ? `old key until ${formatDate(old.expires).replace(/ \d{4}$/, "")}`
        : key.expires
          ? `until ${formatDate(key.expires)}`
          : "";
    return [owner, key.cost_center || "–", formatAmount(key.monthly_budget), until].filter(Boolean).join(" · ");
  }

  function set(name: string, value: string) {
    router.update({ [name]: value });
  }

  function sortBy(column: string) {
    router.update(sortParams(nextSort(sort, column)));
  }
</script>

<div class="titlerow">
  <div>
    <h1 class="phone-sr">Virtual keys</h1>
    {#if list.data}
      <div class="sub desktop-only">
        {#if gateways.several}<strong>{gateways.label}</strong> ·{/if}
        {#if empty && revokedSpend}
          No keys in <code>{list.data.namespace}</code> · {monthLabel(monthOf(now))} · {spendSummary(list.data)}
        {:else if empty}
          No keys in <code>{list.data.namespace}</code> yet
        {:else}
          {live.length} {live.length === 1 ? "key" : "keys"} in <code>{list.data.namespace}</code> · {monthLabel(
            monthOf(now),
          )} · {spendSummary(list.data)}
        {/if}
      </div>
    {/if}
  </div>
  {#if access.write && list.data}
    <button type="button" class="primary desktop-only" onclick={() => (creating = true)}><Plus size={16} />New key</button>
  {/if}
</div>

<Status loading={list.loading} error={list.error} hasData={list.data !== null} what="The keys" />

{#if empty}
  <section class="card empty" aria-labelledby="first-key">
    <KeyRound size={48} strokeWidth={1.5} class="empty-icon" />
    <h2 id="first-key">{access.write ? "Issue the first key" : "No keys yet"}</h2>
    <p class="muted intro">
      A virtual key lets a tool that cannot sign in through your identity provider call models at the gateway. It has
      its own models, monthly budget and expiry date. You see the key once; the gateway stores only its hash.
    </p>
    {#if access.write}
      <button type="button" class="primary" onclick={() => (creating = true)}><Plus size={16} />New key</button>
    {/if}
  </section>
  <section class="card titled" aria-labelledby="gateway-check">
    <h2 id="gateway-check" class="card-head">Gateway check</h2>
    <div class="card-body">
      <Status loading={gateway.loading} error={gateway.error} hasData={gateway.data !== null} what="The gateway check" />
      {#if gateway.data}
        {@const g = gateway.data}
        <div class="okline">
          {#if g.accepted}<CircleCheck size={16} class="tone-ok" />{:else}<CircleX size={16} class="tone-bad" />{/if}
          Policy <code>{g.policy}</code>
          {g.accepted ? "found and accepted" : "not accepted"}, selects Secrets with <code>{g.selector}</code>
          {#if !g.accepted && g.message}: {g.message}{/if}
        </div>
        <div class="okline">
          {#if g.budget_descriptor}<CircleCheck size={16} class="tone-ok" />{:else}<CircleX size={16} class="tone-bad" />{/if}
          {#if g.budget_descriptor}
            Rate limit descriptor <code>{g.budget_descriptor}</code> with a budget from
            <code>apiKey.monthly_budget_units</code>
          {:else}
            No rate limit descriptor with a budget; keys work, but their budgets are not enforced
          {/if}
        </div>
        {#each g.budget_mode_warnings ?? [] as warning (warning)}
          <div class="okline">
            <TriangleAlert size={16} class="tone-warn" />
            Budget modes: {warning}
          </div>
        {/each}
        {#each g.warnings ?? [] as warning (warning)}
          <div class="okline">
            <TriangleAlert size={16} class="tone-warn" />
            Route override: {warning}
          </div>
        {/each}
        {#if g.intake_warning}
          <div class="okline">
            <TriangleAlert size={16} class="tone-warn" />
            Journal intake: {g.intake_warning}
          </div>
        {/if}
        {#each g.token_reference_warnings ?? [] as warning (warning)}
          <div class="okline">
            <TriangleAlert size={16} class="tone-warn" />
            Intake token: {warning}
          </div>
        {/each}
      {/if}
      {#if models.data}
        <div class="okline">
          {#if models.data.length}<CircleCheck size={16} class="tone-ok" />{:else}<CircleX size={16} class="tone-bad" />{/if}
          {models.data.length}
          {models.data.length === 1 ? "model" : "models"} offered{models.data.length ? ":" : ""}
          <span class="chips">
            {#each models.data as m (m.name)}<span class="chip model">{m.name}</span>{/each}
          </span>
        </div>
      {/if}
    </div>
  </section>
{:else if list.data}
  {#if notes.length}
    <section class="card notice attention desktop-only" aria-labelledby="attention">
      <div class="alert-row">
        <TriangleAlert size={16} class="tone-warn" />
        <div class="alert-text">
          <h2 id="attention">Needs attention · {notes.length}</h2>
          {#each notes as note (`${note.name} ${note.short}`)}
            <div><b>{note.name}</b> {note.text}</div>
          {/each}
        </div>
      </div>
    </section>
    <section class="card notice compact phone-only" aria-labelledby="attention-phone">
      <b id="attention-phone">Needs attention · {notes.length}</b>
      <span class="small">{notes.map((n) => `${n.name} ${n.short}`).join(" · ")}</span>
    </section>
  {/if}

  <div class="toolbar">
    <div class="search">
      <Search size={14} />
      <input
        id="f-search"
        class="input"
        type="search"
        aria-label="Search"
        placeholder="Search keys and owners"
        value={filter.search}
        oninput={(e) => set("q", e.currentTarget.value)}
      />
    </div>
    <select
      class="input w190 desktop-only"
      aria-label="Status"
      value={filter.status}
      onchange={(e) => set("status", e.currentTarget.value)}
    >
      <option value="">All statuses</option>
      {#each statuses as s (s)}<option value={s}>{statusLabel(s)}</option>{/each}
    </select>
    <select
      class="input w190 desktop-only"
      aria-label="Cost centre"
      value={filter.costCenter}
      onchange={(e) => set("cost_center", e.currentTarget.value)}
    >
      <option value="">All cost centres</option>
      {#each costCenters as cc (cc)}<option value={cc}>{cc}</option>{/each}
    </select>
    <select
      class="input w190 desktop-only"
      aria-label="Model"
      value={filter.model}
      onchange={(e) => set("model", e.currentTarget.value)}
    >
      <option value="">All models</option>
      {#each modelNames as m (m)}<option value={m}>{m}</option>{/each}
    </select>
    <label class="check desktop-only">
      <input
        type="checkbox"
        checked={filter.revoked}
        onchange={(e) => set("revoked", e.currentTarget.checked ? "1" : "")}
      />
      Revoked keys
    </label>
    <span class="summary desktop-only">{shown.length} of {base.length} {base.length === 1 ? "key" : "keys"}</span>
  </div>

  <section class="card list" class:desktop-only={shown.length > 0} aria-label="Keys">
    <div class="scroll">
      <table>
        <thead class="desktop-only">
          <tr>
            <SortHeader label="Name" column="name" {sort} onsort={sortBy} />
            <SortHeader label="Status" column="status" {sort} onsort={sortBy} />
            <SortHeader label="Cost centre" column="cost_center" {sort} onsort={sortBy} />
            <SortHeader label="Models" column="models" {sort} onsort={sortBy} />
            <SortHeader label="Budget used this month" column="used" {sort} onsort={sortBy} />
            <SortHeader label="Budget" column="budget" num {sort} onsort={sortBy} />
            <SortHeader label="Expires" column="expires" {sort} onsort={sortBy} />
            <SortHeader label="Last call" column="last_call" {sort} onsort={sortBy} />
          </tr>
        </thead>
        <tbody>
          {#each shown as key (key.name)}
            {@const exp = expiresText(key)}
            <tr>
              <td class="name">
                <a href={gateways.href(keyPath(key.name))}>{key.name}</a>
                {#if !key.managed && key.status !== "foreign"}<span class="chip">not from portal</span>{/if}
                {#if key.owner}<br /><span class="small owner" title={contactDetail(key.owner)}
                    >{contactLabel(key.owner)}</span
                  >{/if}
                {#if key.managed && !ended(key) && ownerBinding(key.owner)}<br /><span class="small muted binding"
                    >{key.owner_ambiguous ? "owner ambiguous" : ownerBinding(key.owner)}</span
                  >{/if}
              </td>
              <td>
                <Tone tone={statusTone(key.status)} label={statusLabel(key.status)} />
                {#if key.rotation_due}<br /><Tone tone="warn" label="Rotation due" />{/if}
              </td>
              <td>{key.cost_center || "–"}</td>
              <td>
                <span class="chips">
                  {#each key.models as m (m)}<span class="chip model">{m}</span>{/each}
                </span>
              </td>
              <td>
                {#if ended(key)}
                  <span class="muted">{key.spend_month === null ? "not available" : `${formatAmount(key.spend_month)} spent`}</span>
                {:else if spendKnown(key)}
                  <Bar percent={key.used_percent} />
                  {#if key.credited_month && key.spend_month}<span class="small muted">{spentText(key.spend_month, key.credited_month)}</span>{/if}
                {:else}
                  <span class="muted">not available</span>
                {/if}
              </td>
              <td class="num">
                {formatAmount(key.monthly_budget)}{#if !ended(key) && modeShort(key)}<br /><span class="small"
                    >{modeShort(key)}</span
                  >{/if}
              </td>
              <td class="nowrap">
                {exp.main}{#if exp.extra}<br /><span class="small">{exp.extra}</span>{/if}
              </td>
              <td class="nowrap">{formatRecent(key.last_call, now)}</td>
            </tr>
          {:else}
            <tr><td colspan="8" class="empty-cell">No key matches the filters.</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
    {#if shown.length}
      <div class="legend">
        <span>Bars: purple below 75 %, amber from 75 %, red from 90 %</span>
        <span>Spend from the journal, budget state from the rate limit service</span>
      </div>
    {/if}
  </section>

  {#if shown.length}
    <ul class="mcards phone-only" aria-label="Keys">
      {#each shown as key (key.name)}
        <li class="mcard">
          <div class="top">
            <a href={gateways.href(keyPath(key.name))}>{key.name}</a>
            <span>
              {#if key.rotation_due}<Tone tone="warn" label="Rotation due" />{/if}
              <Tone tone={statusTone(key.status)} label={statusLabel(key.status)} />
            </span>
          </div>
          {#if ended(key)}
            <span class="muted small">{key.spend_month === null ? "spend not available" : `${formatAmount(key.spend_month)} spent`}</span>
          {:else if spendKnown(key)}
            <Bar percent={key.used_percent} />
          {:else}
            <span class="muted small">spend not available</span>
          {/if}
          <div class="small">{cardLine(key)}</div>
        </li>
      {/each}
    </ul>
  {/if}

  {#if gateway.data}
    <GatewayLine gateway={gateway.data} />
  {:else if gateway.error}
    <div class="okline" role="alert"><CircleX size={16} class="tone-bad" /> Gateway check failed: {gateway.error}</div>
  {/if}
{/if}

{#if access.write && list.data}
  <button type="button" class="primary fab phone-only" onclick={() => (creating = true)}><Plus size={16} />New key</button>
{/if}

{#if creating && list.data}
  <NewKeyDialog
    limits={list.data.limits}
    listener={gateway.data?.listener ?? "?"}
    costCenters={distinct(live.map((k) => k.cost_center))}
    {baseUrl}
    onclose={() => (creating = false)}
    oncreated={() => list.load(() => api.keys(gw))}
  />
{/if}


<style>
  .compact {
    padding: 14px 16px;
    gap: 6px;
  }

  .w190 {
    width: 190px;
  }

  .name a {
    font-weight: 600;
    white-space: nowrap;
  }

  .name .chip {
    margin-left: 4px;
  }

  .binding {
    white-space: nowrap;
  }

  .owner {
    display: inline-block;
    max-width: 220px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    vertical-align: bottom;
  }

  .legend {
    padding: 12px 16px 0;
  }

  .empty {
    align-items: center;
    text-align: center;
    padding: 56px 24px;
    gap: 16px;
  }

  .empty :global(.empty-icon) {
    color: var(--primary-text);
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
    background: var(--surface-card);
    border: 1px solid var(--line);
    border-radius: var(--radius-lg);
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
    border-radius: var(--radius-lg);
  }

  .mcard:has(a:focus-visible) {
    outline: 2px solid var(--primary-text);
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

    .toolbar .search {
      max-width: none;
      flex-basis: 100%;
    }
  }
</style>

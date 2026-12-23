<script lang="ts">
  import ChevronRight from "@lucide/svelte/icons/chevron-right";
  import Download from "@lucide/svelte/icons/download";
  import HandCoins from "@lucide/svelte/icons/hand-coins";
  import Search from "@lucide/svelte/icons/search";
  import Bar from "../components/Bar.svelte";
  import BudgetTable from "../components/BudgetTable.svelte";
  import CreditDialog from "../components/CreditDialog.svelte";
  import SortHeader from "../components/SortHeader.svelte";
  import Status from "../components/Status.svelte";
  import type { Access } from "../lib/access";
  import { api, errorMessage } from "../lib/api";
  import { budgetLabel, isCostCentrePot, tightest } from "../lib/budgets";
  import { formatCount, formatRecent, formatTokens, monthLabel } from "../lib/format";
  import { gatewayLabel, keyHref } from "../lib/gateways";
  import { gateways } from "../lib/gateways.svelte";
  import { keyPath, withQuery } from "../lib/links";
  import { formatAmount } from "../lib/money";
  import { Resource } from "../lib/resource.svelte";
  import { router } from "../lib/router.svelte";
  import type { Sort } from "../lib/sort";
  import { budgetTarget } from "../lib/requests";
  import type { Budget, UsageMeasure, UsageRow, UsageTable } from "../lib/types";
  import {
    addressParams,
    apiParams,
    change,
    crumbs,
    drill,
    formatChange,
    hasBudget,
    MEASURES,
    monthChoices,
    named,
    parseUsage,
    rowLabel,
    sortTo,
    TABS,
    topBars,
    type UsageFilter,
    validRange,
  } from "../lib/usage";

  let { access }: { access: Access } = $props();

  const PAGE = 50;
  const BLOCKS = "Used up · blocks calls";
  const now = new Date();
  const months = monthChoices(now);

  const first = new Resource<UsageTable>();
  const caller = new Resource<string>();
  let more: UsageRow[] = $state([]);
  let next: string | null = $state(null);
  let loadingMore = $state(false);
  let moreError = $state("");
  let seq = 0;
  let crediting: Budget | null = $state(null);

  const filter = $derived(parseUsage(router.query, now));
  const tab = $derived(TABS.find((t) => t.value === filter.by) ?? TABS[0]);
  const valid = $derived(validRange(filter));
  const rows = $derived([...(first.data?.rows ?? []), ...more]);
  const sort: Sort = $derived({ column: filter.sort, direction: filter.dir });
  const path = $derived(
    crumbs(filter, named(filter.caller_kind) ? (caller.data ?? "") : "").map((c) => ({
      label: c.label,
      href: c.filter ? href(c.filter) : null,
    })),
  );
  const budget = $derived(hasBudget(filter.by));
  const topModel = $derived(filter.by !== "model");
  const gatewayColumn = $derived(filter.by === "key" && gateways.several && !filter.gateway);
  const columns = $derived(6 + (topModel ? 1 : 0) + (budget ? 1 : 0) + (gatewayColumn ? 1 : 0));
  const bars = $derived(topBars(filter.by, first.data?.rows ?? [], filter.sort));
  const measure = $derived(MEASURES.find((m) => m.value === filter.sort)?.label.toLowerCase() ?? "cost");
  const period = $derived(
    filter.from === filter.to ? monthLabel(filter.to) : `${monthLabel(filter.from)} to ${monthLabel(filter.to)}`,
  );
  const csv = $derived(api.usageCsvUrl(apiParams(filter)));

  function href(f: UsageFilter): string {
    return withQuery("/usage", addressParams(f, now));
  }

  function loadFirst(f: UsageFilter) {
    const mine = ++seq;
    more = [];
    next = null;
    moreError = "";
    first.load(async () => {
      const table = await api.usage(apiParams(f, PAGE));
      if (mine === seq) next = table.next_cursor;
      return table;
    });
  }

  $effect(() => {
    const f = { ...filter };
    if (validRange(f)) loadFirst(f);
  });

  $effect(() => {
    const { from, to, caller_kind, caller: id } = filter;
    if (!named(caller_kind) || !id) return;
    caller.load(async () => {
      const table = await api.usage({ by: caller_kind, from, to, caller_kind, caller: id, limit: 1 });
      return table.rows[0]?.name ?? "";
    });
  });

  async function loadMore() {
    if (!next) return;
    const mine = seq;
    loadingMore = true;
    moreError = "";
    try {
      const table = await api.usage(apiParams(filter, PAGE, next));
      if (mine !== seq) return;
      more = [...more, ...table.rows];
      next = table.next_cursor;
    } catch (error) {
      if (mine === seq) moreError = errorMessage(error);
    } finally {
      if (mine === seq) loadingMore = false;
    }
  }

  function set(change: Partial<UsageFilter>) {
    router.update(addressParams({ ...filter, ...change }, now));
  }

  function sortBy(column: string) {
    set(sortTo(filter, column as UsageMeasure));
  }

  function previousPeriod(t: UsageTable): string {
    return t.previous_from === t.previous_to
      ? monthLabel(t.previous_from)
      : `${monthLabel(t.previous_from)} to ${monthLabel(t.previous_to)}`;
  }

  function measureText(value: number): string {
    if (filter.sort === "tokens") return formatTokens(value);
    if (filter.sort === "requests") return formatCount(value);
    return formatAmount(value.toFixed(2));
  }

  function creditLabel(b: Budget): string {
    return `Credit ${budgetLabel(b)}${gateways.several ? ` on ${gatewayLabel(gateways.list, b.gateway)}` : ""}`;
  }
</script>

{#snippet credit(b: Budget)}
  <button type="button" class="btn" aria-label={creditLabel(b)} onclick={() => (crediting = b)}
    ><HandCoins size={16} />Credit</button
  >
{/snippet}

<div class="titlerow">
  <div>
    <h1>Usage</h1>
    <div class="sub">
      Who used what, from the journal's monthly sums · each call counts once, under the cost centre it was made with
    </div>
  </div>
  {#if valid}
    <a class="btn" href={csv} download><Download size={16} />Download CSV</a>
  {/if}
</div>

<nav class="tabs" aria-label="Usage by">
  {#each TABS as t (t.value)}
    <a href={href({ ...filter, by: t.value, q: "" })} aria-current={t.value === filter.by ? "page" : undefined}>{t.label}</a>
  {/each}
</nav>

{#if path.length}
  <nav class="crumbs" aria-label="Drill-down">
    <ol>
      {#each path as crumb, i (i)}
        <li>
          {#if i > 0}<ChevronRight size={14} aria-hidden="true" />{/if}
          {#if crumb.href}
            <a href={crumb.href}>{crumb.label}</a>
          {:else}
            <span aria-current="location">{crumb.label}</span>
          {/if}
        </li>
      {/each}
    </ol>
  </nav>
{/if}

<div class="toolbar">
  <div class="search">
    <Search size={14} />
    <input
      id="u-search"
      class="input"
      type="search"
      aria-label="Search {tab.many}"
      placeholder={named(filter.by) ? "Name or subject" : `Search ${tab.many}`}
      value={filter.q}
      onchange={(e) => set({ q: e.currentTarget.value.trim() })}
    />
  </div>
  {#if gateways.several}
    <select
      id="u-gateway"
      class="input w170"
      aria-label="Gateway of the calls"
      value={filter.gateway}
      onchange={(e) => set({ gateway: e.currentTarget.value })}
    >
      <option value="">All gateways</option>
      {#each gateways.list as g (g.name)}<option value={g.name}>{g.display_name || g.name}</option>{/each}
    </select>
  {/if}
  <div class="range">
    <label for="u-from">From</label>
    <select id="u-from" class="input w170" value={filter.from} onchange={(e) => set({ from: e.currentTarget.value })}>
      {#each months as m (m.value)}<option value={m.value}>{m.label}</option>{/each}
    </select>
    <label for="u-to">To</label>
    <select id="u-to" class="input w170" value={filter.to} onchange={(e) => set({ to: e.currentTarget.value })}>
      {#each months as m (m.value)}<option value={m.value}>{m.label}</option>{/each}
    </select>
  </div>
  {#if first.data && valid}
    {@const t = first.data.total}
    <span class="summary">
      {formatCount(t.rows)}
      {t.rows === 1 ? tab.one : tab.many} · {formatAmount(t.cost)} · {formatTokens(t.tokens)} tokens · {formatCount(t.requests)}
      {t.requests === 1 ? "request" : "requests"}
    </span>
  {/if}
</div>

{#if !valid}
  <p class="error-text none" role="alert">Choose a From month that is not after the To month.</p>
{:else}
  <Status loading={first.loading} error={first.error} hasData={first.data !== null} what="The usage" />
{/if}

{#if first.data && valid}
  {@const table = first.data}
  {#each table.organisation as org (org.gateway)}
    <section class="card orgbudget" aria-label="Organisation budget{gateways.several ? ` of ${gatewayLabel(gateways.list, org.gateway)}` : ""}">
      <div>
        <strong>Organisation budget</strong>{#if gateways.several}{" · "}{gatewayLabel(gateways.list, org.gateway)}{/if}
        <div class="small muted">Every call through the gateway counts on it this month.</div>
      </div>
      <div class="orgbar">
        <Bar percent={org.percent} />
        <div class="small muted">{formatAmount(org.used)} of {formatAmount(org.amount)} · {formatAmount(org.remaining)} left</div>
        {#if org.used_up}<div class="small tone-bad">{BLOCKS}</div>{/if}
      </div>
      {#if access.write}{@render credit(org)}{/if}
    </section>
  {/each}
  {@const opened = [...table.budgets, ...table.shared_budgets]}
  {#if opened.length || table.budgets_unavailable}
    <section class="card titled" aria-labelledby="u-budgets">
      <h2 id="u-budgets" class="card-head">Budgets this month</h2>
      <div class="card-body">
        {#if table.budgets_unavailable}
          <p class="muted none" role="status">Budget not available right now.</p>
        {/if}
        {#if opened.length}
          <BudgetTable budgets={opened} action={access.write ? credit : undefined} usedUp={BLOCKS}>
            {#snippet note(b)}
              {#if gateways.several}<div class="small muted">{gatewayLabel(gateways.list, b.gateway)}</div>{/if}
              {#if isCostCentrePot(b.entries)}<div class="small muted">Shared: counts everyone in the cost centre</div>{/if}
            {/snippet}
          </BudgetTable>
          <p class="small muted none">The use is the gateway's counter and can differ by cents from the sum of the calls.</p>
        {/if}
      </div>
    </section>
  {/if}
  {#if bars.length}
    <section class="card titled" aria-labelledby="u-top">
      <h2 id="u-top" class="card-head">
        {filter.dir === "desc" ? "Top" : "Bottom"}
        {bars.length} by {measure} · {period}
      </h2>
      <div class="card-body">
        <ol class="bars">
          {#each bars as bar, i (i)}
            <li>
              <span class="bar-label" title={bar.label}>{bar.label}</span>
              <svg class="bar-track" role="img" aria-label="{bar.label}: {measureText(bar.value)}">
                <rect class="bar-fill" width="{bar.width}%" height="12" rx="3" />
              </svg>
              <span class="bar-value" aria-hidden="true">{measureText(bar.value)}</span>
            </li>
          {/each}
        </ol>
      </div>
    </section>
  {/if}

  <section class="card list" aria-label="Usage by {tab.one}">
    <div class="scroll">
      <table>
        <thead>
          <tr>
            <th>{tab.label}</th>
            {#if gatewayColumn}<th>Gateway</th>{/if}
            <SortHeader label="Cost" column="cost" {sort} onsort={sortBy} num />
            <th class="num" title="Against {previousPeriod(table)}">Change</th>
            <SortHeader label="Tokens" column="tokens" {sort} onsort={sortBy} num />
            <SortHeader label="Requests" column="requests" {sort} onsort={sortBy} num />
            {#if topModel}<th>Top model</th>{/if}
            <th>Last call</th>
            {#if budget}<th>Budget</th>{/if}
          </tr>
        </thead>
        <tbody>
          {#each rows as row (`${row.gateway ?? ""}/${row.id}`)}
            {@const target = drill(filter, row)}
            {@const c = change(row.cost, row.previous_cost)}
            <tr>
              <td class="who">
                {#if target}
                  <a href={href(target)} class:none-cc={filter.by === "cost_center" && row.id === ""}>{rowLabel(filter.by, row)}</a>
                {:else}
                  <span class="mono">{rowLabel(filter.by, row)}</span>
                {/if}
                {#if named(filter.by) && rowLabel(filter.by, row) !== row.id}
                  <div class="small muted mono id" title={row.id}>{row.id}</div>
                {:else if filter.by === "key"}
                  <div class="small muted">
                    <a href={keyHref(keyPath(row.id), row.gateway ?? "")}>Key page</a>
                  </div>
                {/if}
              </td>
              {#if gatewayColumn}<td class="nowrap">{gatewayLabel(gateways.list, row.gateway ?? "")}</td>{/if}
              <td class="num">{formatAmount(row.cost)}</td>
              <td class="num nowrap" class:muted={c.kind === "none"} title="{formatAmount(row.previous_cost)} before">
                {formatChange(c)}
              </td>
              <td class="num">{formatTokens(row.tokens)}</td>
              <td class="num">{formatCount(row.requests)}</td>
              {#if topModel}<td class="mono nowrap">{row.top_model ?? "–"}</td>{/if}
              <td class="nowrap">{row.last_call ? formatRecent(row.last_call, now) : "–"}</td>
              {#if budget}
                {@const b = tightest(row.budgets)}
                <td>
                  {#if row.budget}
                    <Bar percent={row.budget.percent} />
                    <div class="small muted">{formatAmount(row.budget.used)} of {formatAmount(row.budget.limit)}</div>
                  {:else if b}
                    <Bar percent={b.percent} />
                    <div class="small muted" title={row.budgets.map((x) => `${budgetLabel(x)}: ${formatAmount(x.used)} of ${formatAmount(x.amount)}`).join("\n")}>
                      {formatAmount(b.used)} of {formatAmount(b.amount)} · {budgetLabel(b)}{#if row.budgets.length > 1}{" "}(+{row.budgets.length - 1}){/if}
                    </div>
                    {#if b.used_up}<div class="small tone-bad">Used up</div>{/if}
                    {#if access.write && filter.by === "model"}{@render credit(b)}{/if}
                  {:else if table.budgets_unavailable && row.id}
                    <span class="small muted">Not available right now</span>
                  {:else}
                    <span class="muted">–</span>
                  {/if}
                </td>
              {/if}
            </tr>
          {:else}
            <tr>
              <td colspan={columns} class="empty-cell">
                {#if filter.q}
                  No {tab.many} in {period} match “{filter.q}”.
                {:else}
                  No {tab.many} with calls in {period}.
                {/if}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  </section>
  {#if next || moreError}
    <div class="more">
      {#if moreError}<p class="error-text none" role="alert">{moreError}</p>{/if}
      {#if next}
        <button type="button" class="btn" disabled={loadingMore} onclick={loadMore}>
          {loadingMore ? "Loading…" : "Load more"}
        </button>
      {/if}
    </div>
  {/if}
{/if}

{#if crediting}
  {@const b = crediting}
  <CreditDialog
    target={budgetTarget(b)}
    used={b.used}
    credit={(input, key) => api.raise(input, key, b.gateway)}
    onclose={() => (crediting = null)}
    ondone={() => loadFirst({ ...filter })}
  />
{/if}

<style>
  .orgbudget {
    flex-direction: row;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 16px;
  }

  .orgbar {
    min-width: 240px;
  }

  .w170 {
    width: 170px;
  }

  .tabs {
    display: flex;
    flex-wrap: wrap;
    gap: 4px;
    border-bottom: 1px solid var(--line);
  }

  .tabs a {
    padding: 8px 12px;
    margin-bottom: -1px;
    border-bottom: 2px solid transparent;
    color: var(--muted);
    text-decoration: none;
    font-weight: 600;
  }

  .tabs a[aria-current="page"] {
    border-bottom-color: var(--primary);
    color: var(--primary-text);
  }

  .crumbs ol {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 4px;
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .crumbs li {
    display: inline-flex;
    align-items: center;
    gap: 4px;
  }

  .crumbs span {
    font-weight: 600;
  }

  .range {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 8px;
  }

  .range label {
    color: var(--muted);
  }

  .bars {
    display: grid;
    grid-template-columns: minmax(120px, 240px) 1fr auto;
    align-items: center;
    gap: 6px 12px;
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .bars li {
    display: contents;
  }

  .bar-label {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .bar-track {
    width: 100%;
    height: 12px;
    display: block;
  }

  .bar-fill {
    fill: var(--primary);
  }

  .bar-value {
    font-variant-numeric: tabular-nums;
    text-align: right;
    white-space: nowrap;
  }

  .who {
    max-width: 320px;
  }

  .id {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .none-cc {
    font-style: italic;
  }

  .more {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 8px;
  }

  .none {
    margin: 0;
  }

  @media (hover: hover) {
    .tabs a:hover {
      color: var(--text);
    }
  }

  @media (max-width: 560px) {
    .toolbar .search {
      max-width: none;
      flex-basis: 100%;
    }

    .w170 {
      width: 100%;
    }

    .bars {
      grid-template-columns: minmax(80px, 120px) 1fr auto;
    }
  }
</style>

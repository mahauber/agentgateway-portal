<script lang="ts">
  import RefreshCw from "@lucide/svelte/icons/refresh-cw";
  import Search from "@lucide/svelte/icons/search";
  import CallDrawer from "../components/CallDrawer.svelte";
  import CallTable from "../components/CallTable.svelte";
  import Status from "../components/Status.svelte";
  import { api, errorMessage } from "../lib/api";
  import {
    type CallFilter,
    callsQuery,
    DEFAULT_RANGE,
    distinctSorted,
    filtered,
    parseRange,
    RANGES,
    rangeLabel,
    rangeStart,
    startsBeforeKept,
  } from "../lib/calls";
  import { CALLER_KINDS } from "../lib/focus";
  import { formatCount, formatDate } from "../lib/format";
  import { gateways } from "../lib/gateways.svelte";
  import { distinct } from "../lib/keys";
  import { METADATA_PARAM, metadataFromQuery } from "../lib/metadata";
  import { Resource } from "../lib/resource.svelte";
  import { router } from "../lib/router.svelte";
  import type { Sort } from "../lib/sort";
  import type { Call, CallerKind, CallList, KeyList, Model } from "../lib/types";

  const PAGE = 50;
  const NEWEST: Sort = { column: "time", direction: "desc" };
  const OLDEST: Sort = { column: "time", direction: "asc" };

  const first = new Resource<CallList>();
  const keys = new Resource<KeyList>();
  const models = new Resource<Model[]>();
  const gw = router.param("gateway");
  keys.load(() => api.keys(gw));
  models.load(() => api.models(gw));

  let now = $state(new Date());
  let more: Call[] = $state([]);
  let next: string | null = $state(null);
  let loadingMore = $state(false);
  let moreError = $state("");
  let open: Call | null = $state(null);
  let seq = 0;

  const metadataNames = $derived([
    ...new Set([
      ...(keys.data?.limits.metadata_names ?? []),
      ...[...router.query.keys()].filter((k) => k.startsWith(METADATA_PARAM)).map((k) => k.slice(METADATA_PARAM.length)),
    ]),
  ]);
  const filter: CallFilter = $derived({
    range: parseRange(router.param("range")),
    caller_kind: router.param("caller_kind") as CallerKind | "",
    caller: router.param("caller"),
    cost_center: router.param("cost_center"),
    model: router.param("model"),
    client: router.param("client"),
    gateway: router.param("gateway"),
    metadata: metadataFromQuery(router.query, metadataNames),
    unpriced: router.param("unpriced") === "1",
    oldest: router.param("sort") === "time" && router.param("dir") !== "desc",
  });
  const rows = $derived([...(first.data?.calls ?? []), ...more]);
  const costCenters = $derived(distinct((keys.data?.keys ?? []).map((k) => k.cost_center)));
  const modelNames = $derived(distinctSorted([...(models.data ?? []).map((m) => m.name), ...rows.map((c) => c.model)]));
  const clients = $derived(distinctSorted(rows.map((c) => c.client)));
  const metadataValues = (name: string) =>
    distinctSorted([
      ...(keys.data?.keys ?? []).map((k) => k.metadata?.[name] ?? ""),
      ...rows.map((c) => c.metadata?.[name] ?? ""),
    ]);

  $effect(() => {
    const f = { ...filter };
    const at = now;
    const from = rangeStart(f.range, at);
    const to = at.toISOString();
    const mine = ++seq;
    more = [];
    next = null;
    moreError = "";
    first.load(async () => {
      const list = await api.calls(callsQuery(f, from, to, PAGE));
      if (mine === seq) next = list.next_cursor;
      return list;
    });
  });

  async function loadMore() {
    const data = first.data;
    if (!data || !next) return;
    const mine = seq;
    loadingMore = true;
    moreError = "";
    try {
      const list = await api.calls(callsQuery(filter, data.from, data.to, PAGE, next));
      if (mine !== seq) return;
      more = [...more, ...list.calls];
      next = list.next_cursor;
    } catch (error) {
      if (mine === seq) moreError = errorMessage(error);
    } finally {
      if (mine === seq) loadingMore = false;
    }
  }

  function set(name: string, value: string) {
    router.update({ [name]: value });
  }

  function sortBy() {
    router.update(filter.oldest ? { sort: "", dir: "" } : { sort: "time", dir: "" });
  }
</script>

<div class="titlerow">
  <div>
    <h1>Calls</h1>
    <div class="sub">One row per model call at the gateway, from the journal · no prompts or answers are stored</div>
  </div>
  <button type="button" class="btn" onclick={() => (now = new Date())}><RefreshCw size={16} />Refresh</button>
</div>

<div class="toolbar">
  <div class="search">
    <Search size={14} />
    <input
      id="l-caller"
      class="input"
      type="search"
      aria-label="Caller"
      placeholder="Caller ID or key name"
      value={filter.caller}
      onchange={(e) => set("caller", e.currentTarget.value.trim())}
    />
  </div>
  {#if gateways.several}
    <select
      id="l-gateway"
      class="input w170"
      aria-label="Gateway of the calls"
      value={filter.gateway}
      onchange={(e) => set("gateway", e.currentTarget.value)}
    >
      <option value="">All gateways</option>
      {#each gateways.list as g (g.name)}<option value={g.name}>{g.display_name || g.name}</option>{/each}
    </select>
  {/if}
  <select
    id="l-range"
    class="input w170"
    aria-label="Time range"
    value={filter.range}
    onchange={(e) => set("range", e.currentTarget.value === DEFAULT_RANGE ? "" : e.currentTarget.value)}
  >
    {#each RANGES as r (r.value)}<option value={r.value}>{r.label}</option>{/each}
  </select>
  <select
    id="l-kind"
    class="input w170"
    aria-label="Callers"
    value={filter.caller_kind}
    onchange={(e) => set("caller_kind", e.currentTarget.value)}
  >
    <option value="">All kinds of callers</option>
    {#each CALLER_KINDS as k (k.value)}<option value={k.value}>{k.label}</option>{/each}
  </select>
  <input
    id="l-cc"
    class="input w170"
    aria-label="Cost centre"
    list="l-cc-list"
    placeholder="All cost centres"
    autocomplete="off"
    value={filter.cost_center}
    onchange={(e) => set("cost_center", e.currentTarget.value.trim())}
  />
  <datalist id="l-cc-list">
    {#each costCenters as cc (cc)}<option value={cc}></option>{/each}
  </datalist>
  <input
    id="l-model"
    class="input w170"
    aria-label="Model"
    list="l-model-list"
    placeholder="All models"
    autocomplete="off"
    value={filter.model}
    onchange={(e) => set("model", e.currentTarget.value.trim())}
  />
  <datalist id="l-model-list">
    {#each modelNames as m (m)}<option value={m}></option>{/each}
  </datalist>
  <input
    id="l-client"
    class="input w170"
    aria-label="Client"
    list="l-client-list"
    placeholder="All clients"
    autocomplete="off"
    value={filter.client}
    onchange={(e) => set("client", e.currentTarget.value.trim())}
  />
  <datalist id="l-client-list">
    {#each clients as c (c)}<option value={c}></option>{/each}
  </datalist>
  {#each metadataNames as name (name)}
    <input
      id="l-metadata-{name}"
      class="input w170"
      aria-label="Metadata {name}"
      list="l-metadata-{name}-list"
      placeholder="Any {name}"
      autocomplete="off"
      value={filter.metadata[name] ?? ""}
      onchange={(e) => set(METADATA_PARAM + name, e.currentTarget.value.trim())}
    />
    <datalist id="l-metadata-{name}-list">
      {#each metadataValues(name) as v (v)}<option value={v}></option>{/each}
    </datalist>
  {/each}
  <label class="check">
    <input
      type="checkbox"
      checked={filter.unpriced}
      onchange={(e) => set("unpriced", e.currentTarget.checked ? "1" : "")}
    />
    Without a price
  </label>
  {#if first.data}
    <span class="summary">
      {formatCount(rows.length)}
      {rows.length === 1 ? "call" : "calls"}{#if next}&nbsp;shown, more to load{/if}
    </span>
  {/if}
</div>

{#if first.data && startsBeforeKept(first.data)}
  <p class="muted kept" role="note">
    Single calls are kept from {formatDate(first.data.kept_from)}, so the call log shows none before that. The cost of
    older calls stays in the daily sums on <a href={gateways.href("/costs")}>Cost data</a>.
  </p>
{/if}

<Status loading={first.loading} error={first.error} hasData={first.data !== null} what="The call log" />

{#if first.data}
  <section class="card list" aria-label="Calls">
    <div class="scroll">
      <CallTable calls={rows} {now} gatewayColumn={!filter.gateway} sort={filter.oldest ? OLDEST : NEWEST} onsort={sortBy} onopen={(c) => (open = c)}>
        {#snippet empty()}
          {#if filtered(filter)}
            No calls in the {rangeLabel(filter.range).toLowerCase()} match the filters.
          {:else}
            No calls in the {rangeLabel(filter.range).toLowerCase()}. Calls appear here once the gateway's access log
            reaches the portal.
          {/if}
        {/snippet}
      </CallTable>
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

{#if open}
  <CallDrawer call={open} {now} onclose={() => (open = null)} />
{/if}

<style>
  .w170 {
    width: 170px;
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

  .kept {
    margin: 0;
  }

  @media (max-width: 560px) {
    .toolbar .search {
      max-width: none;
      flex-basis: 100%;
    }

    .w170 {
      width: 100%;
    }
  }
</style>

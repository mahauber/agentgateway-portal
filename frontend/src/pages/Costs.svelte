<script lang="ts">
  import Download from "@lucide/svelte/icons/download";
  import PriceLosses from "../components/PriceLosses.svelte";
  import Segmented from "../components/Segmented.svelte";
  import Status from "../components/Status.svelte";
  import type { Access } from "../lib/access";
  import { api } from "../lib/api";
  import {
    CALLER_KINDS,
    callerKindLabel,
    type FocusFormat,
    type FocusQuery,
    focusFileName,
    focusPath,
    type PreviewRow,
    previewRows,
  } from "../lib/focus";
  import { formatCount, formatDate, formatTokens, previousMonthRange, wholeMonth } from "../lib/format";
  import { gatewayLabel } from "../lib/gateways";
  import { gateways } from "../lib/gateways.svelte";
  import { distinct } from "../lib/keys";
  import { distinctSorted } from "../lib/calls";
  import { currency, formatAmount, formatZero } from "../lib/money";
  import { Resource } from "../lib/resource.svelte";
  import { router } from "../lib/router.svelte";
  import type { CallerKind, CostSummary, KeyList } from "../lib/types";

  let { access }: { access: Access } = $props();

  const PREVIEW_ROWS = 4;
  const range = previousMonthRange(new Date());

  let from = $state(range.from);
  let to = $state(range.to);
  let callerKind: CallerKind | "" = $state("");
  let costCenter = $state("");
  let metadataInput: Record<string, string> = $state({});
  let format: FocusFormat = $state("csv");

  const summary = new Resource<CostSummary>();
  const preview = new Resource<PreviewRow[]>();
  const keys = new Resource<KeyList[]>();

  const gateway = $derived(gateways.selected);
  const several = $derived(gateways.several);

  $effect(() => {
    if (!access.keyList) return;
    const names = gateway ? [gateway] : several ? gateways.list.map((g) => g.name) : [""];
    keys.load(() => Promise.all(names.map((name) => api.keys(name))));
  });

  const metadataNames = $derived([...new Set((keys.data ?? []).flatMap((list) => list.limits.metadata_names ?? []))]);
  const metadata = $derived(
    Object.fromEntries(
      Object.entries(metadataInput)
        .map(([name, value]) => [name, value.trim()])
        .filter(([name, value]) => value && metadataNames.includes(name)),
    ),
  );
  const metadataValues = (name: string) =>
    distinctSorted((keys.data ?? []).flatMap((list) => list.keys.map((k) => k.metadata?.[name] ?? "")));
  const valid = $derived(/^\d{4}-\d{2}-\d{2}$/.test(from) && /^\d{4}-\d{2}-\d{2}$/.test(to) && from <= to);
  const query: FocusQuery = $derived({
    from,
    to,
    format,
    caller_kind: callerKind,
    cost_center: costCenter,
    gateway,
    metadata,
  });
  const href = $derived(focusPath(query));
  const costCenters = $derived(distinct((keys.data ?? []).flatMap((list) => list.keys.map((k) => k.cost_center))));
  const monthTitle = $derived(wholeMonth(from, to));
  const curl = $derived(
    `curl -H "Authorization: Bearer $TOKEN" \\\n  "${location.origin}${focusPath({ ...query, format: "parquet" })}" -o ${focusFileName({ ...query, format: "parquet" })}`,
  );

  function quantity(text: string): string {
    return /^\d+$/.test(text) ? formatCount(Number(text)) : text;
  }

  $effect(() => {
    if (!valid) return;
    const f = from;
    const t = to;
    const g = gateway;
    const m = metadata;
    summary.load(() => api.costSummary(f, t, g, m));
  });

  $effect(() => {
    if (!valid) return;
    const q: FocusQuery = { from, to, format: "csv", caller_kind: callerKind, cost_center: costCenter, gateway, metadata };
    const tagged = several;
    preview.load(async () => previewRows((await api.focusPreview(q, PREVIEW_ROWS)).rows, tagged));
  });
</script>

<div class="titlerow">
  <div>
    <h1>Cost data</h1>
    <div class="sub">Every model call at the gateway, from the journal · FOCUS 1.5 with the FOCUS for AI conventions</div>
  </div>
  {#if valid}
    <a class="primary" {href} download={focusFileName(query)}><Download size={16} />Download</a>
  {/if}
</div>

<div class="toolbar" role="group" aria-label="Export">
  <div class="range">
    <label for="c-from">From</label>
    <input id="c-from" class="input w170" type="date" bind:value={from} max={to} />
    <label for="c-to">To</label>
    <input id="c-to" class="input w170" type="date" bind:value={to} min={from} />
  </div>
  {#if several}
    <select
      id="c-gateway"
      class="input w190"
      aria-label="Gateway of the costs"
      value={gateway}
      onchange={(e) => router.update({ gateway: e.currentTarget.value })}
    >
      <option value="">All gateways</option>
      {#each gateways.list as g (g.name)}<option value={g.name}>{g.display_name || g.name}</option>{/each}
    </select>
  {/if}
  <select id="c-kind" class="input w190" aria-label="Callers" bind:value={callerKind}>
    <option value="">All kinds of callers</option>
    {#each CALLER_KINDS as k (k.value)}<option value={k.value}>{k.label}</option>{/each}
  </select>
  <input
    id="c-cc"
    class="input w190"
    aria-label="Cost centre"
    list="c-cc-list"
    placeholder="All cost centres"
    autocomplete="off"
    bind:value={costCenter}
  />
  <datalist id="c-cc-list">
    {#each costCenters as cc (cc)}<option value={cc}></option>{/each}
  </datalist>
  {#each metadataNames as name (name)}
    <input
      id="c-metadata-{name}"
      class="input w190"
      aria-label="Metadata {name}"
      list="c-metadata-{name}-list"
      placeholder="Any {name}"
      autocomplete="off"
      value={metadataInput[name] ?? ""}
      onchange={(e) => (metadataInput = { ...metadataInput, [name]: e.currentTarget.value })}
    />
    <datalist id="c-metadata-{name}-list">
      {#each metadataValues(name) as v (v)}<option value={v}></option>{/each}
    </datalist>
  {/each}
  <Segmented
    label="Format"
    options={[
      { value: "csv", label: "CSV" },
      { value: "parquet", label: "Parquet" },
    ]}
    bind:value={format}
  />
</div>
{#if !valid}
  <p class="error-text none" role="alert">Choose a From date that is not after the To date.</p>
{:else if summary.data}
  <div class="small">
    One row per day, caller, model and token direction · {formatCount(summary.data.rows)} rows · {formatAmount(
      summary.data.cost,
    )} · {summary.data.currency}
  </div>
{/if}

<Status loading={summary.loading} error={summary.error} hasData={summary.data !== null} what="The summary" />

{#if summary.data && valid}
  {@const s = summary.data}
  <PriceLosses losses={s.price_losses} />
  <div class="tiles">
    <section class="card tile" aria-label="Total">
      <span class="label muted">{monthTitle ? `${monthTitle} total` : "Total"}</span>
      <span class="big">{formatAmount(s.cost)}</span>
      <span class="hint">{formatCount(s.calls)} calls · {formatTokens(s.tokens)} tokens</span>
    </section>
    <section class="card tile" aria-label="By caller kind">
      <span class="label muted">By caller kind</span>
      <span class="hint">
        {s.by_caller_kind.length
          ? s.by_caller_kind.map((k) => `${callerKindLabel(k.caller_kind)} ${formatAmount(k.cost)}`).join(" · ")
          : "No calls"}
      </span>
    </section>
    {#if several && !gateway && s.by_gateway}
      <section class="card tile" aria-label="By gateway">
        <span class="label muted">By gateway</span>
        <span class="hint">
          {s.by_gateway.length
            ? s.by_gateway.map((g) => `${gatewayLabel(gateways.list, g.gateway)} ${formatAmount(g.cost)}`).join(" · ")
            : "No calls"}
        </span>
      </section>
    {/if}
    <section class="card tile" aria-label="Without a price">
      <span class="label muted">Without a price</span>
      <span class="hint">
        {formatCount(s.unpriced_calls)}
        {s.unpriced_calls === 1 ? "call" : "calls"} at {formatZero()}, tagged <code>agentgateway/unpriced</code>
        {#if s.journal_start}· journal complete since {formatDate(s.journal_start)}{/if}
      </span>
    </section>
  </div>
{/if}

<section class="card titled" aria-labelledby="preview">
  <h2 id="preview" class="card-head">Preview</h2>
  <div class="card-body">
    <Status loading={preview.loading} error={preview.error} hasData={preview.data !== null} what="The preview" />
    {#if preview.data && valid}
      <div class="scroll">
        <table class="small mono preview">
          <thead>
            <tr>
              <th>ChargePeriodStart</th>
              <th>ServiceName</th>
              <th>ResourceName</th>
              <th class="num">ConsumedQuantity</th>
              <th>ConsumedUnit</th>
              <th class="num">BilledCost</th>
              <th>TokenDirection</th>
              <th>TokenCacheAction</th>
              <th>Tags ({several ? "gateway · " : ""}cost_center · caller_kind · caller)</th>
            </tr>
          </thead>
          <tbody>
            {#each preview.data as row, i (i)}
              <tr>
                <td>{row.chargePeriodStart}</td>
                <td>{row.serviceName}</td>
                <td>
                  {row.resourceName}
                  {#if row.unpriced}<span class="chip tone-warn">no price</span>{/if}
                </td>
                <td class="num">{quantity(row.consumedQuantity)}</td>
                <td>{row.consumedUnit}</td>
                <td class="num">{row.billedCost}</td>
                <td>{row.tokenDirection}</td>
                <td>{row.tokenCacheAction}</td>
                <td>{row.tags}</td>
              </tr>
            {:else}
              <tr><td colspan="9" class="empty-cell">No rows in this range.</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
    <div class="small">
      TokenDirection, TokenCacheAction and ModelId are keys of <code>SkuPriceDetails</code>; shown as columns here.
      Also: <code>BillingCurrency</code>
      {summary.data?.currency ?? currency()}, <code>ChargeCategory</code> Usage, <code>ServiceCategory</code> AI and Machine
      Learning, <code>ListCost</code> = <code>EffectiveCost</code> = <code>BilledCost</code>. Columns follow FOCUS 1.5;
      add <code>version=1.4</code> to the address for FOCUS 1.4.
    </div>
  </div>
</section>

<section class="card titled" aria-labelledby="fetch">
  <h2 id="fetch" class="card-head">Fetch it from a tool</h2>
  <div class="card-body">
    <pre class="pre">{curl}</pre>
    <div class="small">Needs a token with the cost reader, reader or admin role.</div>
  </div>
</section>

<style>
  .w170 {
    width: 170px;
  }

  .w190 {
    width: 190px;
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

  .preview {
    font-size: 12.5px;
  }

  .none {
    margin: 0;
  }
</style>

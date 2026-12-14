<script lang="ts">
  import Download from "@lucide/svelte/icons/download";
  import Segmented from "../components/Segmented.svelte";
  import Status from "../components/Status.svelte";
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
  import { distinct } from "../lib/keys";
  import { formatEuro } from "../lib/money";
  import { Resource } from "../lib/resource.svelte";
  import type { CallerKind, CostSummary, KeyList } from "../lib/types";

  const PREVIEW_ROWS = 4;
  const range = previousMonthRange(new Date());

  let from = $state(range.from);
  let to = $state(range.to);
  let callerKind: CallerKind | "" = $state("");
  let costCenter = $state("");
  let format: FocusFormat = $state("csv");

  const summary = new Resource<CostSummary>();
  const preview = new Resource<PreviewRow[]>();
  const keys = new Resource<KeyList>();
  keys.load(() => api.keys());

  const valid = $derived(/^\d{4}-\d{2}-\d{2}$/.test(from) && /^\d{4}-\d{2}-\d{2}$/.test(to) && from <= to);
  const query: FocusQuery = $derived({ from, to, format, caller_kind: callerKind, cost_center: costCenter });
  const href = $derived(focusPath(query));
  const costCenters = $derived(distinct((keys.data?.keys ?? []).map((k) => k.cost_center)));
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
    summary.load(() => api.costSummary(f, t));
  });

  $effect(() => {
    if (!valid) return;
    const q: FocusQuery = { from, to, format: "csv", caller_kind: callerKind, cost_center: costCenter };
    preview.load(async () => previewRows((await api.focusPreview(q, PREVIEW_ROWS)).rows));
  });
</script>

<div class="titlerow">
  <div>
    <h1>Cost data</h1>
    <div class="sub">Every model call at the gateway, from the journal · FOCUS 1.5 with the FOCUS for AI conventions</div>
  </div>
</div>

<section class="card" aria-label="Export">
  <div class="row">
    <div class="field">
      <label class="label strong" for="c-from">From</label>
      <input id="c-from" class="input w170" type="date" bind:value={from} max={to} />
    </div>
    <div class="field">
      <label class="label strong" for="c-to">To</label>
      <input id="c-to" class="input w170" type="date" bind:value={to} min={from} />
    </div>
    <div class="field">
      <label class="label strong" for="c-kind">Callers</label>
      <select id="c-kind" class="input w190" bind:value={callerKind}>
        <option value="">All kinds</option>
        {#each CALLER_KINDS as k (k.value)}<option value={k.value}>{k.label}</option>{/each}
      </select>
    </div>
    <div class="field">
      <label class="label strong" for="c-cc">Cost centre</label>
      <input id="c-cc" class="input w150" list="c-cc-list" placeholder="All" autocomplete="off" bind:value={costCenter} />
      <datalist id="c-cc-list">
        {#each costCenters as cc (cc)}<option value={cc}></option>{/each}
      </datalist>
    </div>
    <div class="field">
      <span class="label strong" aria-hidden="true">Format</span>
      <Segmented
        label="Format"
        options={[
          { value: "csv", label: "CSV" },
          { value: "parquet", label: "Parquet" },
        ]}
        bind:value={format}
      />
    </div>
    <div class="spacer"></div>
    {#if valid}
      <a class="primary" {href} download={focusFileName(query)}><Download size={16} />Download</a>
    {/if}
  </div>
  {#if !valid}
    <p class="error-text" role="alert">Choose a From date that is not after the To date.</p>
  {:else if summary.data}
    <div class="small">
      One row per day, caller, model and token direction · {formatCount(summary.data.rows)} rows · {formatEuro(
        summary.data.cost,
      )} · {summary.data.currency}
    </div>
  {/if}
</section>

<Status loading={summary.loading} error={summary.error} hasData={summary.data !== null} what="The summary" />

{#if summary.data && valid}
  {@const s = summary.data}
  <div class="grid3">
    <section class="card" aria-label="Total">
      <span class="label">{monthTitle ? `${monthTitle} total` : "Total"}</span>
      <span class="big">{formatEuro(s.cost)}</span>
      <span class="small">{formatCount(s.calls)} calls · {formatTokens(s.tokens)} tokens</span>
    </section>
    <section class="card" aria-label="By caller kind">
      <span class="label">By caller kind</span>
      <div class="small">
        {s.by_caller_kind.length
          ? s.by_caller_kind.map((k) => `${callerKindLabel(k.caller_kind)} ${formatEuro(k.cost)}`).join(" · ")
          : "No calls"}
      </div>
    </section>
    <section class="card" aria-label="Without a price">
      <span class="label">Without a price</span>
      <div class="small">
        {formatCount(s.unpriced_calls)}
        {s.unpriced_calls === 1 ? "call" : "calls"} at €0, tagged <code>agentgateway/unpriced</code>
        {#if s.journal_start}· journal complete since {formatDate(s.journal_start)}{/if}
      </div>
    </section>
  </div>
{/if}

<section class="card list" aria-labelledby="preview">
  <h2 id="preview" class="preview-title">Preview</h2>
  <Status loading={preview.loading} error={preview.error} hasData={preview.data !== null} what="The preview" />
  {#if preview.data && valid}
    {#if preview.data.length === 0}
      <p class="muted none">No rows in this range.</p>
    {:else}
      <div class="scroll">
        <table class="mono preview">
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
              <th>Tags (cost_center · caller_kind · caller)</th>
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
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  {/if}
  <div class="small note">
    TokenDirection, TokenCacheAction and ModelId are keys of <code>SkuPriceDetails</code>; shown as columns here. Also:
    <code>BillingCurrency</code>
    {summary.data?.currency ?? "EUR"}, <code>ChargeCategory</code> Usage, <code>ServiceCategory</code> AI and Machine
    Learning, <code>ListCost</code> = <code>EffectiveCost</code> = <code>BilledCost</code>. Columns follow FOCUS 1.5;
    add <code>version=1.4</code> to the address for FOCUS 1.4.
  </div>
</section>

<section class="card" aria-labelledby="fetch">
  <h2 id="fetch">Fetch it from a tool</h2>
  <pre class="pre">{curl}</pre>
  <div class="small">Needs a token with the admin role.</div>
</section>

<style>
  .w170 {
    width: 170px;
  }

  .w190 {
    width: 190px;
  }

  .w150 {
    width: 150px;
  }

  .spacer {
    flex: 1;
  }

  .preview-title {
    padding: 16px 16px 4px;
  }

  .preview {
    font-size: 12.5px;
  }

  .note {
    padding: 10px 16px 0;
  }

  .none {
    margin: 0;
    padding: 0 16px;
  }
</style>

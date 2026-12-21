<script lang="ts">
  import Bell from "@lucide/svelte/icons/bell";
  import Pencil from "@lucide/svelte/icons/pencil";
  import Plus from "@lucide/svelte/icons/plus";
  import Trash from "@lucide/svelte/icons/trash-2";
  import AmountDialog from "../components/AmountDialog.svelte";
  import Status from "../components/Status.svelte";
  import Tone from "../components/Tone.svelte";
  import { api } from "../lib/api";
  import { alertsLine, amountsOf, dimensionLabel, stateHint, stateLabel, stateTone, valuesLabel } from "../lib/budgets";
  import { formatRecent } from "../lib/format";
  import { gateways } from "../lib/gateways.svelte";
  import { formatAmount } from "../lib/money";
  import { Resource } from "../lib/resource.svelte";
  import type { BudgetAmount, BudgetDimension, BudgetPage } from "../lib/types";

  const now = new Date();
  const page = new Resource<BudgetPage>();
  const gateway = gateways.selected;
  let editing: { dimension: BudgetDimension; current: BudgetAmount | null; remove: boolean } | null = $state(null);

  function load() {
    const g = gateway;
    page.load(() => api.budgets(g));
  }

  $effect(load);

  const editable = $derived(page.data !== null && page.data.portal_managed && page.data.writable);
</script>

<div class="titlerow">
  <div>
    <h1>Budgets</h1>
    <div class="sub">
      {#if gateways.several}<strong>{gateways.label}</strong>{" · "}{/if}Monthly amounts of the budgets the gateway's
      policies name · amounts from Git apply unless one is set here
    </div>
  </div>
</div>

<Status loading={page.loading} error={page.error} hasData={page.data !== null} what="The budgets" />

{#if page.data}
  {@const data = page.data}
  {#if data.error}
    <div class="card alert" role="alert">{data.error}</div>
  {/if}
  {#if data.warnings.length}
    <div class="card notice" role="status">
      <ul>
        {#each data.warnings as w (w)}<li>{w}</li>{/each}
      </ul>
    </div>
  {/if}
  {#if !data.portal_managed}
    <div class="card notice" role="status">Amounts come from Git only (<code>budgets.portalManaged</code> is false); this page shows them read-only.</div>
  {/if}
  <p class="small muted">
    Rate limit domain <span class="mono">{data.domain || "–"}</span> · last rendered
    {data.rendered_at ? formatRecent(data.rendered_at, now) : "never"} · at most {formatAmount(data.max_amount)} a counter and month
  </p>

  {#each data.dimensions as dim (dim.id)}
    {@const rows = amountsOf(data.amounts, dim)}
    {@const alerts = alertsLine(dim)}
    <section class="card titled" aria-labelledby="dim-{dim.id}">
      <div class="card-head dimhead">
        <h2 id="dim-{dim.id}">{dimensionLabel(dim)}</h2>
        <span class="small muted mono">{dim.id}</span>
        {#if alerts}<span class="small muted alerts"><Bell size={14} aria-hidden="true" />{alerts}</span>{/if}
        {#if editable && !(dim.organisation && rows.some((r) => r.source === "portal"))}
          <button type="button" class="btn" onclick={() => (editing = { dimension: dim, current: null, remove: false })}>
            <Plus size={16} />Set amount
          </button>
        {/if}
      </div>
      <div class="scroll">
        <table>
          <thead>
            <tr>
              <th>{dim.organisation ? "Budget" : dim.entries.slice(0, dim.max_values).map((e) => e.label || e.name).join(" · ") || "Value"}</th>
              <th class="num">Amount</th>
              <th>From</th>
              {#if !dim.per_person}<th class="num">Used this month</th>{/if}
              <th>State</th>
              {#if editable}<th><span class="sr-only">Actions</span></th>{/if}
            </tr>
          </thead>
          <tbody>
            {#each rows as a (`${a.source}/${a.values.join("/")}`)}
              <tr>
                <td class:muted={a.values.length === 0} class:mono={a.values.length > 0}>{valuesLabel(dim, a.values)}</td>
                <td class="num">{formatAmount(a.amount)}</td>
                <td>
                  {a.source === "portal" ? "Portal" : "Git"}
                  {#if a.git_amount}<div class="small muted">overrides Git's {formatAmount(a.git_amount)}</div>{/if}
                </td>
                {#if !dim.per_person}
                  <td class="num">
                    {#if a.used}{formatAmount(a.used)}{:else if data.used_unavailable && (a.values.length > 0 || dim.organisation)}<span
                        class="small muted">Not available right now</span
                      >{:else}–{/if}
                  </td>
                {/if}
                <td>
                  <Tone tone={stateTone(a.state)} label={stateLabel(a.state)} />
                  {#if stateHint(a)}<div class="small muted" title={a.detail}>{stateHint(a)}</div>{/if}
                </td>
                {#if editable}
                  <td class="actions-cell">
                    <button
                      type="button"
                      class="btn icon"
                      aria-label="Change the amount of {valuesLabel(dim, a.values)}"
                      onclick={() => (editing = { dimension: dim, current: a, remove: false })}><Pencil size={16} /></button
                    >
                    {#if a.source === "portal"}
                      <button
                        type="button"
                        class="btn icon"
                        aria-label="Remove the amount of {valuesLabel(dim, a.values)}"
                        onclick={() => (editing = { dimension: dim, current: a, remove: true })}><Trash size={16} /></button
                      >
                    {/if}
                  </td>
                {/if}
              </tr>
            {:else}
              <tr>
                <td colspan="6" class="empty-cell">
                  No amounts: {dim.per_person ? "nobody" : "no value"} of this budget is limited.
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    </section>
  {:else}
    <p class="muted none">The gateway's budget policies name no budget: a descriptor of unit Tokens with a cost and without a limitOverride.</p>
  {/each}
{/if}

{#if editing && page.data}
  <AmountDialog
    dimension={editing.dimension}
    current={editing.current}
    remove={editing.remove}
    max={page.data.max_amount}
    save={(change) => api.setBudgetAmount(change, gateway)}
    onclose={() => (editing = null)}
    onsaved={load}
  />
{/if}

<style>
  .dimhead {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    justify-content: flex-start;
    gap: 12px;
  }

  .dimhead h2 {
    margin: 0;
    font-size: inherit;
  }

  .dimhead .btn {
    margin-left: auto;
  }

  .dimhead .alerts {
    display: inline-flex;
    align-items: center;
    gap: 4px;
  }

  .actions-cell {
    white-space: nowrap;
    text-align: right;
  }

  .notice ul {
    margin: 0;
    padding-left: 18px;
  }
</style>

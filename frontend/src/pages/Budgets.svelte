<script lang="ts">
  import Bell from "@lucide/svelte/icons/bell";
  import Pencil from "@lucide/svelte/icons/pencil";
  import Plus from "@lucide/svelte/icons/plus";
  import Trash from "@lucide/svelte/icons/trash-2";
  import AmountDialog from "../components/AmountDialog.svelte";
  import CreditDialog from "../components/CreditDialog.svelte";
  import DeclineDialog from "../components/DeclineDialog.svelte";
  import Status from "../components/Status.svelte";
  import Tone from "../components/Tone.svelte";
  import type { Access } from "../lib/access";
  import { api } from "../lib/api";
  import { alertsLine, amountsOf, dimensionLabel, stateHint, stateLabel, stateTone, valuesLabel } from "../lib/budgets";
  import { formatRecent } from "../lib/format";
  import { gateways } from "../lib/gateways.svelte";
  import { formatAmount } from "../lib/money";
  import { personName } from "../lib/people";
  import { Resource } from "../lib/resource.svelte";
  import { decidable, requestStateLabel, requestStateTone, targetLabel } from "../lib/requests";
  import type { BudgetAmount, BudgetDimension, BudgetPage, BudgetRequest, BudgetRequestList } from "../lib/types";

  let { access }: { access: Access } = $props();

  const now = new Date();
  const page = new Resource<BudgetPage>();
  const requests = new Resource<BudgetRequestList>();
  const gateway = gateways.selected;
  let editing: { dimension: BudgetDimension; current: BudgetAmount | null; remove: boolean } | null = $state(null);
  let deciding: { request: BudgetRequest; grant: boolean } | null = $state(null);

  function load() {
    const g = gateway;
    page.load(() => api.budgets(g));
  }

  function loadRequests() {
    const g = gateway;
    requests.load(() => api.budgetRequests(g));
  }

  $effect(load);
  $effect(() => {
    if (access.budgetRequests) loadRequests();
  });

  const editable = $derived(access.write && page.data !== null && page.data.portal_managed && page.data.writable);
  const off = $derived(page.code === "budgets_off");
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

{#if off}
  <div class="card" role="status">
    <strong>Budgets are not set up for this gateway.</strong>
    <p class="muted">
      The portal sets amounts for tiers, cost centres, models and the organisation once its installation names the
      gateway's budget policies. The budgets of single keys work without that.
      <a href="https://mahauber.github.io/agentgateway-portal/docs/budgets/" target="_blank" rel="noopener noreferrer">How to set them up</a>
    </p>
  </div>
{:else}
  <Status loading={page.loading} error={page.error} hasData={page.data !== null} what="The budgets" />
{/if}

{#if !off && (requests.data || requests.error)}
  <section class="card titled" aria-labelledby="b-requests">
    <div class="card-head dimhead">
      <h2 id="b-requests">Requests</h2>
      {#if requests.data}
        <span class="chip {requests.data.open ? 'tone-warn' : ''}" aria-label="{requests.data.open} open">{requests.data.open} open</span>
      {/if}
    </div>
    <Status loading={requests.loading} error={requests.error} hasData={requests.data !== null} what="The requests" />
    {#if requests.data}
      <div class="scroll">
        <table>
          <thead>
            <tr>
              <th>Asked</th>
              <th>By</th>
              <th>For</th>
              <th class="num">Amount</th>
              <th>Reason</th>
              <th>State</th>
              {#if access.write}<th><span class="sr-only">Actions</span></th>{/if}
            </tr>
          </thead>
          <tbody>
            {#each requests.data.requests as r (r.id)}
              <tr>
                <td class="nowrap">{formatRecent(r.created, now)}</td>
                <td>{personName(r.requester.name)}</td>
                <td>{targetLabel(r.target)}</td>
                <td class="num">{formatAmount(r.amount)}</td>
                <td>{r.reason}</td>
                <td>
                  <Tone tone={requestStateTone(r)} label={requestStateLabel(r)} />
                  {#if r.granted}<div class="small">{formatAmount(r.granted)} credited</div>{/if}
                  {#if r.decision}<div class="small muted">“{r.decision}”{#if r.decided_by}{" "}· {r.decided_by.name}{/if}</div>{/if}
                </td>
                {#if access.write}
                  <td class="actions-cell">
                    {#if decidable(r)}
                      <button type="button" class="btn" aria-label="Grant request {r.id}" onclick={() => (deciding = { request: r, grant: true })}>Grant</button>
                      <button type="button" class="btn" aria-label="Decline request {r.id}" onclick={() => (deciding = { request: r, grant: false })}>Decline</button>
                    {/if}
                  </td>
                {/if}
              </tr>
            {:else}
              <tr><td colspan={access.write ? 7 : 6} class="empty-cell">Nobody asked for more budget this month.</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
      {#if requests.data.truncated}
        <p class="small muted none" role="status">
          Showing the newest {requests.data.requests.length} requests of the month; the number of open ones counts them all.
        </p>
      {/if}
    {/if}
  </section>
{/if}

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

{#if deciding}
  {@const d = deciding}
  {#if d.grant}
    <CreditDialog
      target={d.request.target}
      request={d.request}
      credit={(input, key) => api.raise(input, key, gateway)}
      onclose={() => (deciding = null)}
      ondone={loadRequests}
    />
  {:else}
    <DeclineDialog
      request={d.request}
      decline={(reason) => api.declineRequest(d.request.id, reason, gateway)}
      onclose={() => (deciding = null)}
      ondeclined={loadRequests}
    />
  {/if}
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

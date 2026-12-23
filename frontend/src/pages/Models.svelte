<script lang="ts">
  import PriceCells from "../components/PriceCells.svelte";
  import Status from "../components/Status.svelte";
  import Tone from "../components/Tone.svelte";
  import { api } from "../lib/api";
  import { gateways } from "../lib/gateways.svelte";
  import { badges, groupsOf, type Line, routingLabel, routingRule, status, upstreamName } from "../lib/models";
  import { currency } from "../lib/money";
  import { Resource } from "../lib/resource.svelte";
  import type { ListenerModel, ModelsOverview } from "../lib/types";

  const SHOWN = 6;

  const overview = new Resource<ModelsOverview>();
  const gateway = gateways.selected;
  let whole: Record<string, boolean> = $state({});

  overview.load(() => api.modelsOverview(gateway));

  const groups = $derived(overview.data ? groupsOf(overview.data) : null);
</script>

{#snippet chips(model: ListenerModel | null, name: string)}
  {#if model}
    {#each badges(model, name) as badge (badge)}{" "}<span class="chip">{badge}</span>{/each}
  {/if}
{/snippet}

{#snippet provider(entry: Line)}
  {@const upstream = upstreamName(entry)}
  {#if entry.model && !entry.model.routing}
    {entry.model.provider}
    {#if upstream}<div class="small mono">{upstream}</div>{/if}
    {#if entry.model.host}<div class="small">{entry.model.host}</div>{/if}
  {/if}
{/snippet}

{#snippet state(model: ListenerModel)}
  {@const s = status(model)}
  <Tone tone={s.tone} label={s.label} />
  {#if s.detail}<div class="small">{s.detail}</div>{/if}
{/snippet}

<div class="titlerow">
  <div>
    <h1>Models</h1>
    <div class="sub">
      {#if gateways.several}<strong>{gateways.label}</strong>{" · "}{/if}What the gateway offers, what fails over to what,
      and what calls were charged at last · models and prices are set in Git
    </div>
  </div>
</div>

<Status loading={overview.loading} error={overview.error} hasData={overview.data !== null} what="The models" />

{#if overview.data && groups}
  {#if !overview.data.prices_available}
    <div class="card notice" role="status">The journal cannot be read right now, so the prices are missing.</div>
  {/if}
  <section class="card list" aria-label="Models">
    <div class="scroll">
      <table>
        <thead>
          <tr>
            <th>Model</th>
            <th>Provider</th>
            <th class="num">Input</th>
            <th class="num">Output</th>
            <th class="num">Cache read</th>
            <th class="num">Cache write</th>
            <th>Charged on</th>
            <th>Status</th>
          </tr>
        </thead>
        {#each groups.virtual as { model, lines } (model.resource)}
          <tbody aria-label={model.name}>
            <tr class="virtual">
              <td colspan="7">
                <span class="mono strong">{model.name}</span>
                {#if model.routing}
                  {" "}<span class="chip model">{routingLabel(model.routing)}</span>{@render chips(model, model.name)}
                  <span class="small">{routingRule(model.routing)}</span>
                {/if}
              </td>
              <td>{@render state(model)}</td>
            </tr>
            {#each lines as entry (entry.key)}
              <tr class="target">
                <td>
                  <div class="choice">
                    {#if entry.lead}<span class="lead">{entry.lead}</span>{/if}
                    <div>
                      <span class="mono">{entry.name}</span>{@render chips(entry.model, entry.name)}
                      {#if entry.when}<div class="small when" class:mono={entry.when !== "otherwise"}>{entry.when}</div>{/if}
                      {#if !entry.lead}<div class="small">served calls, by a target that cannot be told</div>{/if}
                    </div>
                  </div>
                </td>
                <td>{@render provider(entry)}</td>
                <PriceCells {entry} />
                <td></td>
              </tr>
            {/each}
          </tbody>
        {/each}
        {#if groups.virtual.length && groups.concrete.length}
          <tbody>
            <tr class="virtual"><td colspan="8" class="strong">Concrete models</td></tr>
          </tbody>
        {/if}
        {#each groups.concrete as { model, lines } (model.resource)}
          {@const visible = whole[model.resource] ? lines : lines.slice(0, SHOWN)}
          <tbody aria-label={model.name}>
            {#each visible as entry, i (entry.key)}
              <tr class:target={i > 0}>
                <td>
                  {#if i === 0}
                    <span class="mono strong">{entry.name}</span>{@render chips(model, model.name)}
                  {:else}
                    <span class="mono served">{entry.name}</span>
                  {/if}
                </td>
                <td>{#if i === 0}{@render provider(entry)}{/if}</td>
                <PriceCells {entry} />
                <td>{#if i === 0}{@render state(model)}{/if}</td>
              </tr>
            {/each}
            {#if visible.length < lines.length}
              <tr>
                <td colspan="8">
                  <button type="button" class="btn" onclick={() => (whole[model.resource] = true)}>
                    Show {lines.length - visible.length} more names of {model.name}
                  </button>
                </td>
              </tr>
            {/if}
          </tbody>
        {/each}
        {#if !overview.data.models.length}
          <tbody>
            <tr><td colspan="8" class="empty-cell">No AgentgatewayModel is attached to the gateway's listener.</td></tr>
          </tbody>
        {/if}
      </table>
    </div>
  </section>
  <p class="small none">
    Prices are {currency()} per 1 million tokens: the cost of the newest call with such tokens in the last 28 days, divided
    by its tokens. Output includes reasoning, input excludes cached tokens. “In input” marks cached tokens that cost nothing
    on their own: they are free, or the gateway charged them as input. “–” means no call to read a price from.
  </p>
{/if}

<style>
  tbody:not(:last-child) tr:last-child :global(td) {
    border-bottom: 1px solid var(--line);
  }

  .virtual td {
    background: var(--hover);
  }

  .target td:first-child {
    padding-left: 32px;
  }

  .choice {
    display: flex;
    gap: 12px;
  }

  .lead {
    flex: none;
    min-width: 40px;
    color: var(--muted);
    font-variant-numeric: tabular-nums;
  }

  .when {
    max-width: 320px;
    overflow-wrap: anywhere;
  }

  .served {
    color: var(--muted);
  }

  .none {
    margin: 0;
  }

  @media (max-width: 560px) {
    .target td:first-child {
      padding-left: 16px;
    }

    .choice {
      gap: 8px;
      min-width: 210px;
    }

    .lead {
      min-width: 0;
    }
  }
</style>

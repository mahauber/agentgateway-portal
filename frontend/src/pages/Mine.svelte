<script lang="ts">
  import Bar from "../components/Bar.svelte";
  import Status from "../components/Status.svelte";
  import Tone from "../components/Tone.svelte";
  import { api } from "../lib/api";
  import { formatCount, formatDate, formatDayMonth, formatRecent, formatTokens, monthLabel } from "../lib/format";
  import { keyHref } from "../lib/gateways";
  import { keyPath } from "../lib/links";
  import { modeLabel, statusLabel, statusTone, tokenParts, tokenTotal } from "../lib/keys";
  import { dayRows, severalGateways } from "../lib/mine";
  import { contactDetail, contactLabel } from "../lib/metadata";
  import { formatEuro } from "../lib/money";
  import { Resource } from "../lib/resource.svelte";
  import { router } from "../lib/router.svelte";
  import type { Me, MyKeys, MyUsage } from "../lib/types";

  let { me }: { me: Me } = $props();

  const now = new Date();
  const usage = new Resource<MyUsage>();
  const keys = new Resource<MyKeys>();
  keys.load(() => api.myKeys());

  $effect(() => {
    const month = router.param("month");
    usage.load(() => api.myUsage(month || undefined));
  });

  const data = $derived(usage.data);
  const month = $derived(data ? monthLabel(data.month) : "");
  const rows = $derived(dayRows(data?.by_day ?? []));
  const owned = $derived(keys.data?.keys ?? []);
  const withGateway = $derived(severalGateways(owned));
</script>

<div class="titlerow">
  <div>
    <h1>Mine</h1>
    <div class="sub">Your own model calls through the gateway and the keys you own · {me.name}</div>
  </div>
</div>

{#if data}
  <div class="toolbar" role="group" aria-label="Usage">
    <select
      id="m-month"
      class="input w190"
      aria-label="Month"
      value={data.month}
      onchange={(e) => router.update({ month: e.currentTarget.value === data.months[0] ? "" : e.currentTarget.value })}
    >
      {#each data.months as m (m)}<option value={m}>{monthLabel(m)}</option>{/each}
    </select>
  </div>
{/if}

<Status loading={usage.loading} error={usage.error} hasData={data !== null} what="Your usage" />

{#if data}
  <div class="tiles">
    <section class="card tile" aria-label="Spend in {month}">
      <span class="label muted">Spend in {month}</span>
      <span class="big">{formatEuro(data.spend)}</span>
      <span class="hint">the exact cost of your calls, from the journal</span>
    </section>
    <section class="card tile" aria-label="Calls in {month}">
      <span class="label muted">Calls in {month}</span>
      <span class="big">{formatCount(data.calls)}</span>
      <span class="hint">
        {#if data.unpriced_calls > 0}
          {formatCount(data.unpriced_calls)} without a price, recorded at €0
        {:else}
          on {formatCount(data.by_day.length)} {data.by_day.length === 1 ? "day" : "days"}
        {/if}
      </span>
    </section>
    <section class="card tile" aria-label="Tokens in {month}">
      <span class="label muted">Tokens in {month}</span>
      <span class="big">{formatTokens(tokenTotal(data))}</span>
      <span class="hint">{tokenParts(data) || "no tokens"}</span>
    </section>
  </div>

  <section class="card titled" aria-labelledby="mine-by-model">
    <h2 id="mine-by-model" class="card-head">Spend by model</h2>
    <div class="card-body">
      <div class="scroll">
        <table class="small">
          <thead>
            <tr>
              <th scope="col">Model</th>
              <th scope="col" class="num">Calls</th>
              <th scope="col" class="num">Tokens</th>
              <th scope="col" class="num">Cost</th>
            </tr>
          </thead>
          <tbody>
            {#each data.by_model as m (m.model)}
              <tr>
                <td class="mono">
                  {m.model}{#if m.unpriced_calls > 0}&nbsp;<span class="chip tone-warn">no price</span>{/if}
                </td>
                <td class="num">{formatCount(m.calls)}</td>
                <td class="num">{formatTokens(m.tokens)}</td>
                <td class="num">{formatEuro(m.cost)}</td>
              </tr>
            {:else}
              <tr><td colspan="4" class="empty-cell">No calls in {month}.</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
    </div>
  </section>

  <section class="card titled" aria-labelledby="mine-by-day">
    <h2 id="mine-by-day" class="card-head">By day and model</h2>
    <div class="card-body">
      <div class="scroll">
        <table class="small">
          <thead>
            <tr>
              <th scope="col">Day</th>
              <th scope="col">Model</th>
              <th scope="col" class="num">Calls</th>
              <th scope="col" class="num">Tokens</th>
              <th scope="col" class="num">Cost</th>
            </tr>
          </thead>
          <tbody>
            {#each rows as r (`${r.day} ${r.model}`)}
              <tr>
                {#if r.first}
                  <th scope="row" class="day">
                    {formatDayMonth(`${r.day}T00:00:00Z`)}<br /><span class="small muted">{formatEuro(r.dayCost)}</span>
                  </th>
                {:else}
                  <td></td>
                {/if}
                <td class="mono">
                  {r.model}{#if r.unpricedCalls > 0}&nbsp;<span class="chip tone-warn">no price</span>{/if}
                </td>
                <td class="num">{formatCount(r.calls)}</td>
                <td class="num">{formatTokens(r.tokens)}</td>
                <td class="num">{formatEuro(r.cost)}</td>
              </tr>
            {:else}
              <tr><td colspan="5" class="empty-cell">No calls in {month}.</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
    </div>
  </section>
{/if}

<section class="card titled" aria-labelledby="mine-keys">
  <h2 id="mine-keys" class="card-head">My keys</h2>
  <div class="card-body">
    <Status loading={keys.loading} error={keys.error} hasData={keys.data !== null} what="Your keys" />
    {#if keys.data}
      <div class="scroll">
        <table class="small">
          <thead>
            <tr>
              <th scope="col">Name</th>
              {#if withGateway}<th scope="col">Gateway</th>{/if}
              <th scope="col">Status</th>
              <th scope="col">Budget used this month</th>
              <th scope="col" class="num">Budget</th>
              <th scope="col">Expires</th>
              <th scope="col">Last call</th>
            </tr>
          </thead>
          <tbody>
            {#each owned as key (`${key.gateway}/${key.name}`)}
              <tr>
                <td class="name">
                  {#if me.admin}
                    <a href={keyHref(keyPath(key.name), key.gateway)}>{key.name}</a>
                  {:else}
                    <span class="mono">{key.name}</span>
                  {/if}
                  <br /><span class="small owner" title={contactDetail(key.owner)}>{contactLabel(key.owner)}</span>
                </td>
                {#if withGateway}<td>{key.gateway}</td>{/if}
                <td>
                  <Tone tone={statusTone(key.status)} label={statusLabel(key.status)} />
                  {#if key.rotation_due}<br /><Tone tone="warn" label="Rotation due" />{/if}
                </td>
                <td>
                  {#if key.spend_month === null}
                    <span class="muted">not available</span>
                  {:else}
                    <Bar percent={key.used_percent} />
                    <span class="small muted"
                      >{formatEuro(key.spend_month)} in {formatCount(key.calls_month ?? 0)}
                      {key.calls_month === 1 ? "call" : "calls"}</span
                    >
                  {/if}
                </td>
                <td class="num">
                  {formatEuro(key.monthly_budget)}{#if key.budget_mode !== "hard"}<br /><span class="small"
                      >{modeLabel(key.budget_mode)}</span
                    >{/if}
                </td>
                <td class="nowrap">
                  {key.expires ? formatDate(key.expires) : "–"}{#if key.rotation_due_at && !key.rotation_due}<br /><span
                      class="small">rotate by {formatDate(key.rotation_due_at)}</span
                    >{/if}
                </td>
                <td class="nowrap">{formatRecent(key.last_call, now)}</td>
              </tr>
            {:else}
              <tr>
                <td colspan={withGateway ? 7 : 6} class="empty-cell">
                  You own no keys. A key is yours when its owner is your e-mail address, your sign-in, or a group of
                  yours.
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </div>
</section>

<style>
  .day {
    text-align: left;
    vertical-align: top;
    font-weight: 600;
    white-space: nowrap;
  }

  .owner {
    color: var(--muted);
  }
</style>

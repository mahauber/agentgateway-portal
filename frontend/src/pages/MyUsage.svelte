<script lang="ts">
  import Ban from "@lucide/svelte/icons/ban";
  import Bell from "@lucide/svelte/icons/bell";
  import Download from "@lucide/svelte/icons/download";
  import HandCoins from "@lucide/svelte/icons/hand-coins";
  import RotateCw from "@lucide/svelte/icons/rotate-cw";
  import TimerOff from "@lucide/svelte/icons/timer-off";
  import AlertChannelDialog from "../components/AlertChannelDialog.svelte";
  import Bar from "../components/Bar.svelte";
  import BudgetTable from "../components/BudgetTable.svelte";
  import RevokeDialog from "../components/RevokeDialog.svelte";
  import RequestDialog from "../components/RequestDialog.svelte";
  import RevokePreviousDialog from "../components/RevokePreviousDialog.svelte";
  import RotateDialog from "../components/RotateDialog.svelte";
  import Status from "../components/Status.svelte";
  import Tone from "../components/Tone.svelte";
  import type { Access } from "../lib/access";
  import { api, errorMessage } from "../lib/api";
  import { formatCount, formatDate, formatDayMonth, formatRecent, formatTokens, monthLabel } from "../lib/format";
  import { keyHref } from "../lib/gateways";
  import { keyPath } from "../lib/links";
  import { modeLabel, statusLabel, statusTone, tokenParts, tokenTotal } from "../lib/keys";
  import { dayRows, gatewayOf, ownerActions, severalGateways } from "../lib/mine";
  import { contactDetail, contactLabel } from "../lib/metadata";
  import { formatAmount, formatZero } from "../lib/money";
  import { Resource } from "../lib/resource.svelte";
  import { router } from "../lib/router.svelte";
  import { saveFile } from "../lib/save";
  import { budgetTarget, hasOpenRequest, isPerPerson, keyTarget, requestStateLabel, requestStateTone, targetLabel, wire } from "../lib/requests";
  import type { Me, MyBudgetRequests, MyGateway, MyKey, MyKeys, MyUsage, RaiseTarget } from "../lib/types";

  let { me, access }: { me: Me; access: Access } = $props();

  const now = new Date();
  const usage = new Resource<MyUsage>();
  const keys = new Resource<MyKeys>();
  const requests = new Resource<MyBudgetRequests>();
  keys.load(() => api.myKeys());
  requests.load(() => api.myRequests());

  $effect(() => {
    const month = router.param("month");
    usage.load(() => api.myUsage(month || undefined));
  });

  const data = $derived(usage.data);
  const month = $derived(data ? monthLabel(data.month) : "");
  const rows = $derived(dayRows(data?.by_day ?? []));
  const owned = $derived(keys.data?.keys ?? []);
  const withGateway = $derived(severalGateways(owned));
  const mine = $derived(requests.data?.requests ?? []);
  const current = $derived(data !== null && data.month === data.months[0]);
  const withActions = $derived(owned.some((k) => ownerActions(k, now).any || requestable(k)));
  const columns = $derived(6 + (withGateway ? 1 : 0) + (withActions ? 1 : 0));
  let asking: { target: RaiseTarget; gateway: string } | null = $state(null);
  let preparing = $state(false);
  let downloadError = $state("");

  async function downloadMyData() {
    preparing = true;
    downloadError = "";
    try {
      const { file, name } = await api.myData();
      saveFile(file, name);
    } catch (error) {
      downloadError = errorMessage(error);
    } finally {
      preparing = false;
    }
  }

  function requestable(key: MyKey): boolean {
    return (
      key.monthly_budget !== null &&
      !["expired", "revoked", "removed"].includes(key.status) &&
      keys.data !== null &&
      gatewayOf(keys.data, key.gateway).budgets === true
    );
  }

  function requested(gateway: string, target: RaiseTarget): boolean {
    return hasOpenRequest(mine, gateway, target);
  }

  function reloadRequests() {
    requests.load(() => api.myRequests());
  }

  type Action = "rotate" | "revoke-previous" | "alerts" | "revoke";
  let open: { kind: Action; key: MyKey; options: MyGateway } | null = $state(null);
  let notice = $state("");
  const etag = (key: MyKey) => `"${key.resource_version}"`;

  function reloadKeys() {
    keys.load(() => api.myKeys());
  }

  function changedMeanwhile() {
    notice = "The key was changed meanwhile. My keys now shows it as it is; try again.";
    reloadKeys();
  }

  function act(kind: Action, key: MyKey, list: MyKeys) {
    notice = "";
    open = { kind, key, options: gatewayOf(list, key.gateway) };
  }
</script>

<div class="titlerow">
  <div>
    <h1>My usage</h1>
    <div class="sub">Your own model calls through the gateway and the keys you own · {me.name}</div>
  </div>
  <button type="button" class="btn" disabled={preparing} onclick={downloadMyData}
    ><Download size={16} />{preparing ? "Preparing your data…" : "Download my data"}</button
  >
</div>

{#if downloadError}
  <div class="card alert" role="alert"><strong>Your data was not downloaded.</strong><span>{downloadError}</span></div>
{/if}

{#if data && !data.person_id_missing}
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

{#if data?.person_id_missing}
  <div class="card alert" role="alert">
    <strong>Your calls cannot be found.</strong>
    <span
      >Your sign-in carries no person id, so the portal cannot tell which calls and budgets are yours. Sign out and in
      again; if this stays, ask an admin: the identity provider does not send the claim the portal reads to name
      people.</span
    >
  </div>
{:else if data}
  <div class="tiles">
    <section class="card tile" aria-label="Spend in {month}">
      <span class="label muted">Spend in {month}</span>
      <span class="big">{formatAmount(data.spend)}</span>
      <span class="hint">the exact cost of your calls, from the journal</span>
    </section>
    <section class="card tile" aria-label="Calls in {month}">
      <span class="label muted">Calls in {month}</span>
      <span class="big">{formatCount(data.calls)}</span>
      <span class="hint">
        {#if data.unpriced_calls > 0}
          {formatCount(data.unpriced_calls)} without a price, recorded at {formatZero()}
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

  {#if data.budgets.length || data.budgets_unavailable}
    <section class="card titled" aria-labelledby="mine-budgets">
      <h2 id="mine-budgets" class="card-head">My budgets this month</h2>
      <div class="card-body">
        {#if data.budgets_unavailable}
          <p class="muted none" role="status">Budget not available right now.</p>
        {:else}
          <BudgetTable budgets={data.budgets}>
            {#snippet action(b)}
              {#if current && isPerPerson(b)}
                {#if requested(b.gateway, budgetTarget(b))}
                  <span class="small muted">Requested</span>
                {:else}
                  <button
                    type="button"
                    class="btn compact"
                    aria-label="Request more of {targetLabel(budgetTarget(b))}"
                    onclick={() => (asking = { target: budgetTarget(b), gateway: b.gateway })}><HandCoins size={14} />Request more</button
                  >
                {/if}
              {/if}
            {/snippet}
          </BudgetTable>
          <p class="small muted none">
            The use is the gateway's counter and can differ by cents from the sum of your calls. Once a budget is used
            up, calls get 429 until the month ends or an admin raises it; ask for more with Request more.
          </p>
        {/if}
      </div>
    </section>
  {/if}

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
                <td class="num">{formatAmount(m.cost)}</td>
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
                    {formatDayMonth(`${r.day}T00:00:00Z`)}<br /><span class="small muted">{formatAmount(r.dayCost)}</span>
                  </th>
                {:else}
                  <td></td>
                {/if}
                <td class="mono">
                  {r.model}{#if r.unpricedCalls > 0}&nbsp;<span class="chip tone-warn">no price</span>{/if}
                </td>
                <td class="num">{formatCount(r.calls)}</td>
                <td class="num">{formatTokens(r.tokens)}</td>
                <td class="num">{formatAmount(r.cost)}</td>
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
    {#if notice}<div class="card alert" role="alert">{notice}</div>{/if}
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
              {#if withActions}<th scope="col">Actions</th>{/if}
            </tr>
          </thead>
          <tbody>
            {#each owned as key (`${key.gateway}/${key.name}`)}
              <tr>
                <td class="name">
                  {#if access.opens("key")}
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
                      >{formatAmount(key.spend_month)} in {formatCount(key.calls_month ?? 0)}
                      {key.calls_month === 1 ? "call" : "calls"}{#if key.credited_month}{" "}· {formatAmount(key.credited_month)}
                        credited{/if}</span
                    >
                  {/if}
                </td>
                <td class="num">
                  {formatAmount(key.monthly_budget)}{#if key.budget_mode !== "hard"}<br /><span class="small"
                      >{modeLabel(key.budget_mode)}</span
                    >{/if}
                </td>
                <td class="nowrap">
                  {key.expires ? formatDate(key.expires) : "–"}{#if key.rotation_due_at && !key.rotation_due}<br /><span
                      class="small">rotate by {formatDate(key.rotation_due_at)}</span
                    >{/if}
                </td>
                <td class="nowrap">{formatRecent(key.last_call, now)}</td>
                {#if withActions && keys.data}
                  {@const list = keys.data}
                  {@const can = ownerActions(key, now)}
                  {@const channels = gatewayOf(list, key.gateway).alert_channels}
                  <td>
                    {#if can.any || requestable(key)}
                      <div class="acts" role="group" aria-label="Actions on {key.name}">
                        {#if requestable(key)}
                          {#if requested(key.gateway, keyTarget(key.name))}
                            <span class="small muted">More requested</span>
                          {:else}
                            <button
                              type="button"
                              class="btn compact"
                              onclick={() => (asking = { target: keyTarget(key.name), gateway: key.gateway })}
                              ><HandCoins size={14} />Request more</button
                            >
                          {/if}
                        {/if}
                        {#if can.any}
                          <button type="button" class="btn compact" onclick={() => act("rotate", key, list)}
                            ><RotateCw size={14} />Rotate</button
                          >
                          {#if can.revokePrevious}
                            <button type="button" class="btn compact" onclick={() => act("revoke-previous", key, list)}
                              ><TimerOff size={14} />Revoke previous key</button
                            >
                          {/if}
                          {#if channels.length || key.alerts}
                            <button type="button" class="btn compact" onclick={() => act("alerts", key, list)}
                              ><Bell size={14} />Alerts: {key.alerts?.channel || "none"}</button
                            >
                          {/if}
                          <button type="button" class="btn compact bad" onclick={() => act("revoke", key, list)}
                            ><Ban size={14} />Revoke</button
                          >
                        {/if}
                      </div>
                    {/if}
                  </td>
                {/if}
              </tr>
            {:else}
              <tr>
                <td colspan={columns} class="empty-cell">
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

{#if mine.length || requests.error}
  <section class="card titled" aria-labelledby="mine-requests">
    <h2 id="mine-requests" class="card-head">My requests for more budget</h2>
    <div class="card-body">
      <Status loading={requests.loading} error={requests.error} hasData={requests.data !== null} what="Your requests" />
      <div class="scroll">
        <table class="small">
          <thead>
            <tr>
              <th scope="col">Asked</th>
              <th scope="col">For</th>
              <th scope="col" class="num">Amount</th>
              <th scope="col">Reason</th>
              <th scope="col">State</th>
            </tr>
          </thead>
          <tbody>
            {#each mine as r (`${r.gateway}/${r.id}`)}
              <tr>
                <td class="nowrap">{formatRecent(r.created, now)}</td>
                <td>{targetLabel(r.target)}{#if withGateway}<br /><span class="small muted">{r.gateway}</span>{/if}</td>
                <td class="num">{formatAmount(r.amount)}</td>
                <td>{r.reason}</td>
                <td>
                  <Tone tone={requestStateTone(r)} label={requestStateLabel(r)} />
                  {#if r.granted}<br /><span class="small">{formatAmount(r.granted)} credited for {monthLabel(r.month)}</span>{/if}
                  {#if r.decision}<br /><span class="small muted">“{r.decision}”{#if r.decided_by}{" "}· {r.decided_by.name}{/if}</span>{/if}
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    </div>
  </section>
{/if}

{#if asking}
  {@const a = asking}
  <RequestDialog
    target={a.target}
    send={(amount, reason) => api.requestBudget(a.gateway, { target: wire(a.target), amount, reason })}
    onclose={() => (asking = null)}
    onsent={reloadRequests}
  />
{/if}

{#if open}
  {@const key = open.key}
  {@const options = open.options}
  {#if open.kind === "rotate"}
    <RotateDialog
      name={key.name}
      overlaps={options.rotation_overlaps}
      baseUrl={options.base_url || "https://<your gateway>/v1"}
      rotate={(overlap, reason) => api.rotateMyKey(key.gateway, key.name, overlap, reason)}
      onclose={() => (open = null)}
      onrotated={reloadKeys}
    />
  {:else if open.kind === "revoke-previous"}
    <RevokePreviousDialog
      name={key.name}
      revoke={(reason) => api.revokeMyPrevious(key.gateway, key.name, etag(key), reason)}
      onclose={() => (open = null)}
      onrevoked={reloadKeys}
      onconflict={changedMeanwhile}
    />
  {:else if open.kind === "alerts"}
    <AlertChannelDialog
      name={key.name}
      current={key.alerts?.channel ?? ""}
      offered={options.alert_channels}
      save={(channel, reason) => api.setMyAlertChannel(key.gateway, key.name, etag(key), channel, reason)}
      onclose={() => (open = null)}
      onsaved={reloadKeys}
      onconflict={changedMeanwhile}
    />
  {:else}
    <RevokeDialog
      name={key.name}
      revoke={(reason, confirm) => api.revokeMyKey(key.gateway, key.name, reason, confirm)}
      onclose={() => (open = null)}
      onrevoked={reloadKeys}
    />
  {/if}
{/if}

<style>
  .acts {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
  }

  .compact {
    min-height: 28px;
    padding: 0 10px;
    gap: 6px;
  }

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

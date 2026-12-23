<script lang="ts">
  import ArrowLeft from "@lucide/svelte/icons/arrow-left";
  import Ban from "@lucide/svelte/icons/ban";
  import HandCoins from "@lucide/svelte/icons/hand-coins";
  import Pencil from "@lucide/svelte/icons/pencil";
  import RotateCw from "@lucide/svelte/icons/rotate-cw";
  import TimerOff from "@lucide/svelte/icons/timer-off";
  import Unlink from "@lucide/svelte/icons/unlink";
  import Bar from "../components/Bar.svelte";
  import CallDrawer from "../components/CallDrawer.svelte";
  import CallTable from "../components/CallTable.svelte";
  import CreditDialog from "../components/CreditDialog.svelte";
  import EditDialog from "../components/EditDialog.svelte";
  import PriceLosses from "../components/PriceLosses.svelte";
  import RevokeDialog from "../components/RevokeDialog.svelte";
  import RevokePreviousDialog from "../components/RevokePreviousDialog.svelte";
  import RotateDialog from "../components/RotateDialog.svelte";
  import UnbindOwnerDialog from "../components/UnbindOwnerDialog.svelte";
  import Segments from "../components/Segments.svelte";
  import SortHeader from "../components/SortHeader.svelte";
  import Status from "../components/Status.svelte";
  import Tone from "../components/Tone.svelte";
  import type { Access } from "../lib/access";
  import { alertsSummary } from "../lib/alerts";
  import { api } from "../lib/api";
  import {
    formatCount,
    formatDate,
    formatDateTime,
    formatDayTime,
    formatRecent,
    formatTime,
    formatTokens,
    monthName,
    nextMonthStart,
  } from "../lib/format";
  import {
    actorName,
    budgetNote,
    createdBy,
    currentGeneration,
    describe,
    distinct,
    ended,
    issuedAt,
    lifetimeNote,
    modeText,
    ownerBinding,
    ownerNote,
    previousKey,
    repeats,
    resultLabel,
    resultTone,
    rotationNote,
    rotationText,
    statusLabel,
    statusTone,
    tokenParts,
    tokenTotal,
  } from "../lib/keys";
  import { DEFAULT_GATEWAY } from "../lib/gateways";
  import { gateways } from "../lib/gateways.svelte";
  import { rangeStart } from "../lib/calls";
  import { withQuery } from "../lib/links";
  import { contactDetail, contactLabel, isBound, metadataEntries, metadataParams } from "../lib/metadata";
  import { amountOrder, formatAmount, formatZero } from "../lib/money";
  import { keyTarget } from "../lib/requests";
  import { Resource } from "../lib/resource.svelte";
  import { router } from "../lib/router.svelte";
  import { nextSort, parseSort, type SortKeys, sortParams, sortRows } from "../lib/sort";
  import type { Call, CallList, Gateway, KeyDetail, KeyList, ModelUsage } from "../lib/types";

  let { name, access }: { name: string; access: Access } = $props();

  const RECENT_CALLS = 10;
  const now = new Date();
  const month = monthName(now);
  const detail = new Resource<{ detail: KeyDetail; etag: string }>();
  const list = new Resource<KeyList>();
  const gateway = new Resource<Gateway>();
  const gw = gateways.selected;
  const recentGateway = gateways.several ? gw || DEFAULT_GATEWAY : "";
  const allCalls = $derived(withQuery("/calls", { caller_kind: "virtual_key", caller: name, range: "all", gateway: recentGateway }));
  const recent = new Resource<CallList>();
  detail.load(() => api.key(name, gw));
  list.load(() => api.keys(gw));
  gateway.load(() => api.gateway(gw));
  recent.load(() =>
    api.calls({
      from: rangeStart("all", now),
      to: now.toISOString(),
      caller_kind: "virtual_key",
      caller: name,
      gateway: recentGateway,
      limit: RECENT_CALLS,
    }),
  );

  let openCall: Call | null = $state(null);

  let dialog: "edit" | "rotate" | "revoke-previous" | "unbind" | "revoke" | "credit" | null = $state(null);
  const budgetsOn = $derived(gateways.list.find((g) => g.name === (gw || DEFAULT_GATEWAY))?.budgets === true);
  let conflict = $state(false);

  const data = $derived(detail.data?.detail ?? null);
  const key = $derived(data?.key ?? null);
  const gone = $derived(key !== null && ended(key));
  const usage = $derived(data?.usage ?? null);
  const revisions = $derived([...(data?.revisions ?? [])].sort((a, b) => b.revision - a.revision));
  const created = $derived(createdBy(revisions));
  const issued = $derived(issuedAt(revisions));
  const current = $derived(key ? currentGeneration(key) : undefined);
  const previous = $derived(key ? previousKey(key, new Date()) : undefined);
  const namespace = $derived(list.data?.namespace ?? "");
  const baseUrl = $derived(gateway.data?.base_url || "https://<your gateway>/v1");
  const costCenters = $derived(distinct((list.data?.keys ?? []).map((k) => k.cost_center)));
  const note = $derived(key && !gone ? budgetNote(key, now) : null);
  const rotation = $derived(key ? rotationNote(key) : null);
  const binding = $derived(key ? ownerBinding(key.owner) : null);
  const ambiguous = $derived(key && !gone ? ownerNote(key) : null);
  const lifetime = $derived(key && list.data ? lifetimeNote(key, list.data.limits.max_lifetime_days) : null);
  const tokens = $derived(usage ? tokenTotal(usage) : 0);
  const parts = $derived(usage ? tokenParts(usage) : "");
  const sortKeys: SortKeys<ModelUsage> = {
    model: (m) => m.model,
    real_model: (m) => m.real_model,
    calls: (m) => m.calls,
    tokens: (m) => m.tokens,
    cost: (m) => amountOrder(m.cost),
  };
  const sort = $derived(parseSort(router.param("sort"), router.param("dir"), Object.keys(sortKeys)));
  const byModel = $derived(sortRows(usage?.by_model ?? [], sort, sortKeys));

  function sortBy(column: string) {
    router.update(sortParams(nextSort(sort, column)));
  }

  function reload() {
    detail.load(() => api.key(name, gw));
  }

  function reloadAfterConflict() {
    conflict = false;
    reload();
  }
</script>

<div class="titlerow">
  <div>
    <h1>{key?.name ?? name}</h1>
    {#if key}
      <div class="sub">
        <Tone tone={statusTone(key.status)} label={statusLabel(key.status)} />
        {#if key.rotation_due}<Tone tone="warn" label="Rotation due" />{/if}
        · {key.cost_center || "no cost centre"}
        {#if created}· created {#if created.actor}by {created.actor}{" "}{/if}on {formatDate(created.time)}{/if}
        {#if !key.managed}· not from portal{/if}
        {#if gateways.several}· gateway {gateways.label}{/if}
      </div>
    {/if}
  </div>
  <div class="row">
    {#if access.write && key?.managed && !gone && list.data}
      <button type="button" class="btn" onclick={() => (dialog = "edit")}><Pencil size={16} />Edit</button>
      <button type="button" class="btn" onclick={() => (dialog = "rotate")}><RotateCw size={16} />Rotate</button>
      {#if previous}
        <button type="button" class="btn" onclick={() => (dialog = "revoke-previous")}
          ><TimerOff size={16} />Revoke previous key</button
        >
      {/if}
      {#if isBound(key.owner)}
        <button type="button" class="btn" onclick={() => (dialog = "unbind")}><Unlink size={16} />Unbind owner</button>
      {/if}
      <button type="button" class="btn bad" onclick={() => (dialog = "revoke")}><Ban size={16} />Revoke</button>
    {/if}
    {#if access.write && key && !gone && key.monthly_budget && budgetsOn}
      <button type="button" class="btn" onclick={() => (dialog = "credit")}><HandCoins size={16} />Credit</button>
    {/if}
    <a class="btn" href={gateways.href("/")}><ArrowLeft size={16} />All keys</a>
  </div>
</div>

<Status
  loading={detail.loading}
  error={detail.status === 404 ? "" : detail.error}
  hasData={detail.data !== null}
  what="The key"
/>

{#if detail.status === 404}
  <div class="card notice" role="alert">
    <strong>There is no key named {name}.</strong>
    <span><a href={gateways.href("/audit", { key: name })}>Look for it in the audit log.</a></span>
  </div>
{:else if key}
  {#if gone}
    <div class="card notice" role="status">
      <strong>
        {key.status === "revoked" ? "Revoked" : "Removed"}{#if key.revoked_at}&nbsp;on {formatDateTime(key.revoked_at)}{/if}.
      </strong>
      <span>
        {key.status === "revoked" ? "This key" : "This key has no Secret any more and"} no longer works at the gateway. What it
        spent in {month} stays in the journal and in the total of the key list.
      </span>
    </div>
  {/if}

  {#if conflict}
    <div class="card notice" role="alert">
      <strong>This key was changed by someone else since you opened it.</strong>
      <span>Your change was not saved. Reload the key, check the new values and make your change again.</span>
      <div><button type="button" class="btn" onclick={reloadAfterConflict}>Reload</button></div>
    </div>
  {/if}

  {#if usage}<PriceLosses losses={usage.price_losses} ofKey />{/if}

  {#if note}
    <div class="card notice" role="status">
      <strong>{key.name} {note.text}</strong>
    </div>
  {/if}

  {#if rotation}
    <div class="card notice" role="status">
      <strong>{key.name} {rotation.text}</strong>
      {#if access.write}
        <span>Rotate it with an overlap, give the new key to its users, then revoke the previous key.</span>
      {/if}
    </div>
  {/if}

  {#if ambiguous}
    <div class="card notice" role="status">
      <strong>{key.name} {ambiguous.text}</strong>
      <span
        >Nobody matches the owner by its e-mail address now: the key is missing from My usage and only admins act on it.
        {#if access.write}Check who owns the key and edit the owner, for example to the owner's subject.{/if}</span
      >
    </div>
  {/if}

  {#if lifetime}
    <div class="card notice" role="status">
      <strong>{key.name} {lifetime.text}</strong>
      {#if access.write}
        <span>
          {key.managed
            ? "Edit the key and choose an expiry within the limit."
            : "It was not created in the portal; change its expiry where it was written."}
        </span>
      {/if}
    </div>
  {/if}

  <div class="tiles">
    <section class="card tile" aria-label="Spend in {month}">
      <span class="label muted">Spend in {month}</span>
      <span class="big">{usage ? formatAmount(usage.spend) : "–"}</span>
      {#if !usage}
        <span class="hint">not available: the journal cannot be read</span>
      {:else if gone}
        <span class="hint">{statusLabel(key.status).toLowerCase()}, no further calls</span>
      {:else if key.monthly_budget}
        <Bar percent={key.used_percent} />
        <span class="hint">
          of {formatAmount(key.monthly_budget)}{#if key.credited_month}{" "}· {formatAmount(key.credited_month)} credited this
            month, the bar counts the rest{/if} · resets {formatDayTime(nextMonthStart(now).toISOString())} UTC
        </span>
      {:else}
        <span class="hint">no budget</span>
      {/if}
    </section>
    <section class="card tile" aria-label="Calls in {month}">
      <span class="label muted">Calls in {month}</span>
      <span class="big">{usage ? formatCount(usage.calls) : "–"}</span>
      <span class="hint">
        {#if usage}
          last call {formatRecent(key.last_call, now)}{#if usage.last_client}&nbsp;· {usage.last_client}{/if}
        {:else}
          not available
        {/if}
      </span>
    </section>
    <section class="card tile" aria-label="Tokens in {month}">
      <span class="label muted">Tokens in {month}</span>
      <span class="big">{usage ? formatTokens(tokens) : "–"}</span>
      <span class="hint">{usage ? parts || "no tokens yet" : "not available"}</span>
    </section>
  </div>

  <section class="card titled" aria-labelledby="details">
    <h2 id="details" class="card-head">Details</h2>
    <div class="card-body">
      <dl class="desc">
        <dt>Owner</dt>
        <dd>
          {contactLabel(key.owner)}{#if key.owner && contactDetail(key.owner)}<span class="small"
              >&nbsp;· {contactDetail(key.owner)}</span
            >{/if}{#if key.managed && !gone && binding}<span class="small">&nbsp;· {binding}</span>{/if}
        </dd>
        <dt>Purpose</dt>
        <dd>{key.purpose || "–"}</dd>
        {#if metadataEntries(key.metadata).length}
          <dt>Metadata</dt>
          <dd>
            <span class="chips">
              {#each metadataEntries(key.metadata) as [name, value] (name)}
                <a
                  class="chip"
                  href={withQuery("/calls", { range: "30d", ...metadataParams({ [name]: value }) })}
                  title="Calls with {name} {value}">{name}: {value}</a
                >
              {/each}
            </span>
          </dd>
        {/if}
        <dt>Models</dt>
        <dd>
          <span class="chips">{#each key.models as m (m)}<span class="chip model">{m}</span>{/each}</span>
          {#if key.models.includes("*")}
            <span class="hint warn-text"
              ><code>*</code> admits every model, also those added later; a model without a price in the gateway's
              catalog is free for this key.</span
            >
          {/if}
        </dd>
        <dt>Monthly budget</dt>
        <dd>
          {formatAmount(key.monthly_budget)}{#if !gone}&nbsp;· {modeText(key.budget_mode, key.throttle_requests_per_minute)}{/if}
        </dd>
        {#if key.requests_per_minute || key.tokens_per_minute}
          <dt>Limits</dt>
          <dd>
            {[
              key.requests_per_minute ? `${formatCount(key.requests_per_minute)} requests per minute` : "",
              key.tokens_per_minute ? `${formatCount(key.tokens_per_minute)} tokens per minute` : "",
            ]
              .filter(Boolean)
              .join(" · ")}
          </dd>
        {/if}
        <dt>Issued / expires</dt>
        <dd>{issued ? formatDate(issued) : "–"} / {key.expires ? formatDate(key.expires) : "–"}</dd>
        {#if key.managed && !gone}
          <dt>Rotation reminder</dt>
          <dd>{rotationText(key)}</dd>
          <dt>Alerts</dt>
          <dd>{alertsSummary(key.alerts, list.data?.limits.alert_budget_thresholds ?? [])}</dd>
        {/if}
        {#if current}
          <dt>Current key</dt>
          <dd>generation {current.generation}{#if issued}&nbsp;since {formatDate(issued)}{/if}</dd>
          <dt>Secret</dt>
          <dd class="mono">{namespace ? `${namespace}/` : ""}{current.secret}</dd>
        {/if}
        {#if gateway.data}
          <dt>At the gateway</dt>
          <dd>
            {#if gone}
              <Tone tone="off" label="No longer loaded" />
            {:else if gateway.data.accepted && key.status !== "expired"}
              <Tone tone="ok" label="Loaded" />
            {:else if gateway.data.accepted}
              <Tone tone="off" label="Refused after expiry" />
            {:else}
              <Tone tone="bad" label="Policy not accepted" />
            {/if}
            <span class="small">checked {formatTime(gateway.data.checked_at)}</span>
          </dd>
        {/if}
      </dl>
    </div>
  </section>

  <section class="card titled" aria-labelledby="by-model">
    <h2 id="by-model" class="card-head">Spend by model</h2>
    <div class="card-body">
      {#if !usage}
        <p class="muted none">Not available: the journal cannot be read right now.</p>
      {:else}
        <div class="scroll">
          <table class="small">
            <thead>
              <tr>
                <SortHeader label="Model" column="model" {sort} onsort={sortBy} />
                <SortHeader label="Real model" column="real_model" {sort} onsort={sortBy} />
                <SortHeader label="Calls" column="calls" num {sort} onsort={sortBy} />
                <SortHeader label="Tokens" column="tokens" num {sort} onsort={sortBy} />
                <SortHeader label="Cost" column="cost" num {sort} onsort={sortBy} />
              </tr>
            </thead>
            <tbody>
              {#each byModel as m (m.model + (m.real_model ?? ""))}
                <tr>
                  <td class="mono">
                    {m.model}
                    {#if m.unpriced_calls > 0}
                      <span
                        class="chip tone-warn"
                        title="{formatCount(m.unpriced_calls)} {m.unpriced_calls === 1
                          ? 'call'
                          : 'calls'} without a price, recorded at {formatZero()}">no price</span
                      >
                    {/if}
                  </td>
                  <td class="mono">{m.real_model || "–"}</td>
                  <td class="num">{formatCount(m.calls)}</td>
                  <td class="num">{formatTokens(m.tokens)}</td>
                  <td class="num">{formatAmount(m.cost)}</td>
                </tr>
              {:else}
                <tr><td colspan="5" class="empty-cell">No calls in {month} yet.</td></tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </div>
  </section>

  <section class="card titled" aria-labelledby="recent-calls">
    <div class="card-head">
      <h2 id="recent-calls" class="head-title">Recent calls</h2>
      <a class="small" href={allCalls}>All calls of this key</a>
    </div>
    <div class="card-body">
      {#if recent.error}
        <p class="muted none">Not available: {recent.error}</p>
      {:else if recent.data}
        <div class="scroll">
          <CallTable calls={recent.data.calls} {now} compact onopen={(c) => (openCall = c)}>
            {#snippet empty()}No calls recorded for this key.{/snippet}
          </CallTable>
        </div>
      {:else}
        <p class="muted none" role="status">Loading…</p>
      {/if}
    </div>
  </section>

  <section class="card titled" aria-labelledby="revisions">
    <h2 id="revisions" class="card-head">Revisions</h2>
    <div class="card-body">
      {#if revisions.length}
        <ol class="tl">
          {#each revisions as rev (rev.revision)}
            {@const d = describe(rev)}
            {@const n = repeats(rev)}
            <li class="ev">
              <span class="rev">v{rev.revision}</span>
              <div>
                <b>{d.title}</b>
                {#if d.detail.length}<Segments parts={d.detail} />{/if}
                · {actorName(rev)}{#if rev.actor_role === "owner"}{" "}<span class="small">as owner</span>{/if} · {formatDateTime(rev.time)}
                {#if rev.result !== "done"}
                  · <Tone tone={resultTone(rev.result)} label={resultLabel(rev.result)} />
                  {#if rev.message}<span class="small">{rev.message}</span>{/if}
                  {#if n > 1}<span class="small">· {n} times, last {formatDateTime(rev.last_time ?? rev.time)}</span>{/if}
                {/if}
                {#if rev.reason}<div class="small">“{rev.reason}”</div>{/if}
              </div>
            </li>
          {/each}
        </ol>
      {:else}
        <p class="muted none">
          {key.managed ? "No revisions." : "This key was not created in the portal and has no revisions."}
        </p>
      {/if}
    </div>
  </section>

  {#if openCall}
    <CallDrawer call={openCall} {now} onclose={() => (openCall = null)} />
  {/if}

  {#if list.data && dialog === "edit" && detail.data}
    <EditDialog
      keyData={key}
      etag={detail.data.etag}
      limits={list.data.limits}
      listener={gateway.data?.listener ?? "?"}
      {costCenters}
      onclose={() => (dialog = null)}
      onsaved={reload}
      onconflict={() => (conflict = true)}
    />
  {:else if list.data && dialog === "rotate"}
    <RotateDialog
      name={key.name}
      overlaps={list.data.limits.rotation_overlaps}
      {baseUrl}
      rotate={(overlap, reason) => api.rotateKey(key.name, overlap, reason, gateways.selected)}
      onclose={() => (dialog = null)}
      onrotated={reload}
    />
  {:else if dialog === "revoke-previous" && detail.data}
    <RevokePreviousDialog
      name={key.name}
      revoke={(reason) => api.revokePrevious(key.name, detail.data?.etag ?? "", reason, gateways.selected)}
      onclose={() => (dialog = null)}
      onrevoked={reload}
      onconflict={() => (conflict = true)}
    />
  {:else if dialog === "credit"}
    <CreditDialog
      target={keyTarget(key.name)}
      credit={(input, key) => api.raise(input, key, gateways.selected)}
      onclose={() => (dialog = null)}
      ondone={reload}
    />
  {:else if dialog === "unbind" && detail.data}
    <UnbindOwnerDialog
      name={key.name}
      email={key.owner?.email ?? ""}
      unbind={(reason) => api.unbindOwner(key.name, detail.data?.etag ?? "", reason, gateways.selected)}
      onclose={() => (dialog = null)}
      onunbound={reload}
      onconflict={() => (conflict = true)}
    />
  {:else if dialog === "revoke"}
    <RevokeDialog
      name={key.name}
      revoke={(reason, confirm) => api.revokeKey(key.name, reason, confirm, gateways.selected)}
      onclose={() => (dialog = null)}
      onrevoked={() => router.go(gateways.href("/"))}
    />
  {/if}
{/if}


<style>
  .sub {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0 6px;
  }

  .none {
    margin: 0;
  }

  .head-title {
    margin: 0;
    font-size: 16px;
    font-weight: 600;
  }

  .tl {
    display: flex;
    flex-direction: column;
    margin: -10px 0;
    padding: 0;
    list-style: none;
  }

  .ev {
    display: grid;
    grid-template-columns: 56px 1fr;
    gap: 12px;
    padding: 10px 0;
    border-bottom: 1px solid var(--line);
  }

  .ev:last-child {
    border-bottom: 0;
  }

  .rev {
    font-family: var(--mono);
    font-size: 13px;
    color: var(--muted);
    padding-top: 2px;
  }
</style>

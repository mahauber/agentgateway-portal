<script lang="ts">
  import Download from "@lucide/svelte/icons/download";
  import Search from "@lucide/svelte/icons/search";
  import { untrack } from "svelte";
  import Segments from "../components/Segments.svelte";
  import SortHeader from "../components/SortHeader.svelte";
  import Status from "../components/Status.svelte";
  import Tone from "../components/Tone.svelte";
  import { api } from "../lib/api";
  import { AMOUNT_ACTIONS, amountChange, amountTarget } from "../lib/budgets";
  import { formatRecent, monthLabel, monthOf, recentMonths } from "../lib/format";
  import { AUDIT_ACTIONS, actionLabel, actorName, describe, distinct, repeats, resultLabel, resultTone } from "../lib/keys";
  import { gateways } from "../lib/gateways.svelte";
  import { keyPath } from "../lib/links";
  import { personName } from "../lib/people";
  import { Resource } from "../lib/resource.svelte";
  import { router } from "../lib/router.svelte";
  import { nextSort, parseSort, type SortKeys, sortParams, sortRows } from "../lib/sort";
  import type { AuditRow, Revision } from "../lib/types";

  const isKeyRevision = (r: AuditRow): r is Revision => r.kind === undefined || r.kind === "key";

  const now = new Date();
  const months = recentMonths(now, 13);
  const rows = new Resource<AuditRow[]>();
  let actors: string[] = $state([]);

  const month = $derived(router.param("month") || monthOf(now));
  const action = $derived(router.param("action"));
  const actor = $derived(router.param("actor"));
  const key = $derived(router.param("key"));
  const kind = $derived(router.param("kind"));
  const gateway = gateways.selected;
  const filter = $derived({ kind, month, action, actor, key, gateway });

  const sortKeys: SortKeys<AuditRow> = {
    time: (r) => r.time,
    key: (r) => (isKeyRevision(r) ? r.name : amountTarget(r)),
    action: (r) => (isKeyRevision(r) ? describe(r).title : actionLabel(r.action)),
    actor: actorName,
    result: (r) => resultLabel(r.result),
  };
  const sort = $derived(parseSort(router.param("sort"), router.param("dir"), Object.keys(sortKeys)));
  const shown = $derived(sortRows(rows.data ?? [], sort, sortKeys));

  $effect(() => {
    const f = { kind, month, action, actor, key, gateway };
    rows.load(() => api.audit(f));
  });

  $effect(() => {
    if (rows.data) {
      const seen = rows.data.map((r) => r.actor);
      actors = distinct([...untrack(() => actors), ...seen]);
    }
  });

  function set(name: string, value: string) {
    router.update({ [name]: value });
  }

  function sortBy(column: string) {
    router.update(sortParams(nextSort(sort, column)));
  }
</script>

<div class="titlerow">
  <div>
    <h1>Audit log</h1>
    <div class="sub">
      {#if gateways.several}<strong>{gateways.label}</strong>{" · "}{/if}Every write to a key, done or refused, and
      every change of a budget in the portal, kept 13 months · amounts from Git are in Git's history
    </div>
  </div>
  <a class="btn" href={api.auditCsvUrl(filter)} download><Download size={16} />Download CSV</a>
</div>

<div class="toolbar">
  <div class="search">
    <Search size={14} />
    <input
      id="a-key"
      class="input"
      type="search"
      aria-label="Key"
      placeholder="Search a key name"
      value={filter.key}
      onchange={(e) => set("key", e.currentTarget.value.trim())}
    />
  </div>
  <select id="a-kind" class="input w190" aria-label="Kind" value={filter.kind} onchange={(e) => set("kind", e.currentTarget.value)}>
    <option value="">Keys and budgets</option>
    <option value="key">Keys</option>
    <option value="amount">Budget amounts</option>
    <option value="request">Budget requests</option>
    <option value="decline">Declined requests</option>
    <option value="raise">Raises</option>
    <option value="carry_over">Changes of tier</option>
  </select>
  <select
    id="a-month"
    class="input w190"
    aria-label="Month"
    value={filter.month}
    onchange={(e) => set("month", e.currentTarget.value)}
  >
    {#each months as m (m)}<option value={m}>{monthLabel(m)}</option>{/each}
  </select>
  <select
    id="a-action"
    class="input w190"
    aria-label="Action"
    value={filter.action}
    onchange={(e) => set("action", e.currentTarget.value)}
  >
    <option value="">All actions</option>
    {#each [...AUDIT_ACTIONS, ...AMOUNT_ACTIONS] as a (a)}<option value={a}>{actionLabel(a)}</option>{/each}
  </select>
  <select
    id="a-actor"
    class="input w190"
    aria-label="By"
    value={filter.actor}
    onchange={(e) => set("actor", e.currentTarget.value)}
  >
    <option value="">Everyone</option>
    {#each actors as a (a)}<option value={a}>{personName(a)}</option>{/each}
  </select>
  {#if rows.data}
    <span class="summary">{rows.data.length} {rows.data.length === 1 ? "write" : "writes"}</span>
  {/if}
</div>

<Status loading={rows.loading} error={rows.error} hasData={rows.data !== null} what="The audit log" />

{#if rows.data}
  <section class="card list" aria-label="Audit log">
    <div class="scroll">
      <table>
        <thead>
          <tr>
            <SortHeader label="Time" column="time" {sort} onsort={sortBy} />
            <SortHeader label="Key or budget" column="key" {sort} onsort={sortBy} />
            <SortHeader label="Action" column="action" {sort} onsort={sortBy} />
            <SortHeader label="By" column="actor" {sort} onsort={sortBy} />
            <th>Change</th>
            <SortHeader label="Result" column="result" {sort} onsort={sortBy} />
          </tr>
        </thead>
        <tbody>
          {#each shown as rev (isKeyRevision(rev) ? `${rev.name}/${rev.revision}` : `${rev.kind}/${rev.time}/${amountTarget(rev)}`)}
            {#if !isKeyRevision(rev)}
              <tr>
                <td class="nowrap">{formatRecent(rev.time, now)}</td>
                <td>
                  <a
                    href={rev.budget.target === "key" && rev.budget.key ? gateways.href(keyPath(rev.budget.key)) : gateways.href("/budgets")}
                    class="mono">{amountTarget(rev)}</a
                  >
                </td>
                <td>{actionLabel(rev.action)}</td>
                <td>{actorName(rev)}</td>
                <td>{amountChange(rev)}{#if rev.reason}{" · "}“{rev.reason}”{/if}</td>
                <td>
                  <Tone tone={resultTone(rev.result)} label={resultLabel(rev.result)} />
                  {#if rev.message}<span class="small">{rev.message}</span>{/if}
                </td>
              </tr>
            {:else}
              {@const d = describe(rev)}
              {@const n = repeats(rev)}
              <tr>
                <td class="nowrap">{formatRecent(rev.time, now)}</td>
                <td><a href={gateways.href(keyPath(rev.name))}>{rev.name}</a></td>
                <td>{d.title}</td>
                <td>{actorName(rev)}{#if rev.actor_role === "owner"}{" "}<span class="small nowrap">as owner</span>{/if}</td>
                <td>
                  {#if d.detail.length}<Segments parts={d.detail} />{:else if rev.reason}“{rev.reason}”{/if}
                </td>
                <td>
                  <Tone tone={resultTone(rev.result)} label={resultLabel(rev.result)} />
                  {#if rev.message}<span class="small">{rev.message}</span>{/if}
                  {#if n > 1}<span class="small">· {n} times, last {formatRecent(rev.last_time, now)}</span>{/if}
                </td>
              </tr>
            {/if}
          {:else}
            <tr><td colspan="6" class="empty-cell">No writes in {monthLabel(filter.month)} match the filters.</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
  </section>
{/if}

<style>
  .w190 {
    width: 190px;
  }

  @media (max-width: 560px) {
    .toolbar .search {
      max-width: none;
      flex-basis: 100%;
    }
  }
</style>

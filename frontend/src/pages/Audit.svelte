<script lang="ts">
  import { untrack } from "svelte";
  import Segments from "../components/Segments.svelte";
  import Status from "../components/Status.svelte";
  import Tone from "../components/Tone.svelte";
  import { api } from "../lib/api";
  import { formatRecent, monthLabel, monthOf, recentMonths } from "../lib/format";
  import { AUDIT_ACTIONS, actionLabel, describe, distinct, repeats, resultLabel, resultTone } from "../lib/keys";
  import { keyPath } from "../lib/links";
  import { Resource } from "../lib/resource.svelte";
  import { router } from "../lib/router.svelte";
  import type { Revision } from "../lib/types";

  const now = new Date();
  const months = recentMonths(now, 13);
  const rows = new Resource<Revision[]>();
  let actors: string[] = $state([]);

  const filter = $derived({
    month: router.param("month") || monthOf(now),
    action: router.param("action"),
    actor: router.param("actor"),
    key: router.param("key"),
  });

  $effect(() => {
    const f = filter;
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
</script>

<div class="titlerow">
  <div>
    <h1>Audit log</h1>
    <div class="sub">Every write to a key, done or refused · kept 13 months</div>
  </div>
  <a class="btn" href={api.auditCsvUrl(filter)} download>Download CSV</a>
</div>

<div class="row">
  <div class="field">
    <label class="label" for="a-month">Month</label>
    <select id="a-month" class="input w180" value={filter.month} onchange={(e) => set("month", e.currentTarget.value)}>
      {#each months as m (m)}<option value={m}>{monthLabel(m)}</option>{/each}
    </select>
  </div>
  <div class="field">
    <label class="label" for="a-action">Action</label>
    <select id="a-action" class="input w170" value={filter.action} onchange={(e) => set("action", e.currentTarget.value)}>
      <option value="">All</option>
      {#each AUDIT_ACTIONS as a (a)}<option value={a}>{actionLabel(a)}</option>{/each}
    </select>
  </div>
  <div class="field">
    <label class="label" for="a-actor">By</label>
    <select id="a-actor" class="input w150" value={filter.actor} onchange={(e) => set("actor", e.currentTarget.value)}>
      <option value="">All</option>
      {#each actors as a (a)}<option value={a}>{a}</option>{/each}
    </select>
  </div>
  <div class="field grow">
    <label class="label" for="a-key">Key</label>
    <input
      id="a-key"
      class="input"
      type="search"
      placeholder="Name"
      value={filter.key}
      onchange={(e) => set("key", e.currentTarget.value.trim())}
    />
  </div>
</div>

<Status loading={rows.loading} error={rows.error} hasData={rows.data !== null} what="The audit log" />

{#if rows.data}
  {#if rows.data.length === 0}
    <p class="muted none">No writes in {monthLabel(filter.month)} match the filters.</p>
  {:else}
    <section class="card list" aria-label="Audit log">
      <div class="scroll">
        <table>
          <thead>
            <tr><th>Time</th><th>Key</th><th>Action</th><th>By</th><th>Change</th><th>Result</th></tr>
          </thead>
          <tbody>
            {#each rows.data as rev (`${rev.name}/${rev.revision}`)}
              {@const d = describe(rev)}
              {@const n = repeats(rev)}
              <tr>
                <td class="nowrap">{formatRecent(rev.time, now)}</td>
                <td><a href={keyPath(rev.name)}>{rev.name}</a></td>
                <td>{d.title}</td>
                <td>{rev.actor}</td>
                <td>
                  {#if d.detail.length}<Segments parts={d.detail} />{:else if rev.reason}“{rev.reason}”{/if}
                </td>
                <td>
                  <Tone tone={resultTone(rev.result)} label={resultLabel(rev.result)} />
                  {#if rev.message}<span class="small">{rev.message}</span>{/if}
                  {#if n > 1}<span class="small">· {n} times, last {formatRecent(rev.last_time, now)}</span>{/if}
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    </section>
  {/if}
{/if}

<style>
  .w180 {
    width: 180px;
  }

  .w170 {
    width: 170px;
  }

  .w150 {
    width: 150px;
  }

  .none {
    margin: 0;
  }
</style>

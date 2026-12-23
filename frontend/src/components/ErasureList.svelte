<script lang="ts">
  import { formatRecent } from "../lib/format";
  import { personalDataDocs } from "../lib/links";
  import { changeLines, erasureState, errorLines, leftLines, personName } from "../lib/people";
  import type { Erasure } from "../lib/types";
  import Tone from "./Tone.svelte";

  let { erasures, now }: { erasures: Erasure[]; now: Date } = $props();

  const finished = $derived(erasures.some((e) => e.state === "done"));

  function progress(e: Erasure): string {
    if (e.state === "failed") return "Nothing was changed. Settle it and start again.";
    if (e.state === "done")
      return `${formatRecent(e.done_at, now)}, after ${e.passes} ${e.passes === 1 ? "pass" : "passes"}`;
    if (e.passes === 0) return "The first pass runs within a minute";
    return `Pass ${e.passes}${e.next_pass_at ? ` · next ${formatRecent(e.next_pass_at, now)}` : ""}`;
  }
</script>

{#if finished}
  <p class="reminder">
    <strong>Done here is not done everywhere.</strong> Files of the FOCUS export in a bucket still hold the old id: after
    an erasure is done, run the export once with <code>MONTHS_BACK=12</code>.
    <a href={personalDataDocs("sums-and-late-records")} target="_blank" rel="noopener noreferrer">What else keeps the id</a>
  </p>
{/if}
<div class="scroll">
  <table>
    <thead>
      <tr>
        <th>Asked</th>
        <th>Reason</th>
        <th>State</th>
        <th>Changed</th>
        <th>Stays</th>
      </tr>
    </thead>
    <tbody>
      {#each erasures as e (e.id)}
        {@const state = erasureState(e)}
        <tr>
          <td>
            <span class="nowrap">{formatRecent(e.created, now)}</span>
            <div class="small">{personName(e.by.name)}</div>
          </td>
          <td class="reason">{e.reason}</td>
          <td class="state">
            <Tone tone={state.tone} label={state.label} />
            <div class="small">{progress(e)}</div>
            {#each errorLines(e.errors) as line (line)}<div class="small">{line}</div>{/each}
          </td>
          <td>
            {#each changeLines(e.counts) as line (line)}<div class="nowrap">{line}</div>{:else}<span class="muted">–</span
              >{/each}
          </td>
          <td class="left">
            {#each leftLines(e.left) as l (l.code)}
              <div>{l.text}<div class="small">{l.why}</div></div>
            {:else}<span class="muted">–</span>{/each}
          </td>
        </tr>
      {:else}
        <tr><td colspan="5" class="empty-cell">Nobody was erased yet.</td></tr>
      {/each}
    </tbody>
  </table>
</div>

<style>
  .reminder {
    margin: 0;
    padding: 12px 24px;
    border-bottom: 1px solid var(--line);
  }

  td {
    vertical-align: top;
  }

  .empty-cell {
    vertical-align: middle;
  }

  .reason {
    min-width: 160px;
    overflow-wrap: anywhere;
  }

  .state {
    min-width: 200px;
  }

  .left {
    min-width: 280px;
  }

  .left > div + div {
    margin-top: 6px;
  }
</style>

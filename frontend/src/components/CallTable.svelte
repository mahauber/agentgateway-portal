<script lang="ts">
  import ExternalLink from "@lucide/svelte/icons/external-link";
  import type { Snippet } from "svelte";
  import { callerKindName, callKey, formatCallTime, formatDuration, statusTone } from "../lib/calls";
  import { formatTokens } from "../lib/format";
  import { gatewayLabel, keyHref } from "../lib/gateways";
  import { gateways } from "../lib/gateways.svelte";
  import { keyPath } from "../lib/links";
  import { formatAmount, formatZero } from "../lib/money";
  import type { Sort } from "../lib/sort";
  import type { Call } from "../lib/types";
  import SortHeader from "./SortHeader.svelte";
  import Tone from "./Tone.svelte";

  let {
    calls,
    now,
    compact = false,
    gatewayColumn = false,
    sort = null,
    onsort,
    onopen,
    empty,
  }: {
    calls: Call[];
    now: Date;
    compact?: boolean;
    gatewayColumn?: boolean;
    sort?: Sort | null;
    onsort?: (column: string) => void;
    onopen: (call: Call) => void;
    empty: Snippet;
  } = $props();

  const showGateway = $derived(gatewayColumn && gateways.several);
  const columns = $derived((compact ? 8 : 9) + (showGateway ? 1 : 0));
</script>

<table class:small={compact} class:calls={!compact}>
  <thead>
    <tr>
      {#if onsort}
        <SortHeader label="Time" column="time" {sort} onsort={onsort} />
      {:else}
        <th>Time</th>
      {/if}
      {#if !compact}
        <th>Caller</th>
      {/if}
      {#if showGateway}<th>Gateway</th>{/if}
      <th>Model</th>
      <th>Client</th>
      <th class="num">Tokens in / out</th>
      <th class="num">Cost</th>
      <th>Status</th>
      <th class="num">Duration</th>
      <th>Trace</th>
    </tr>
  </thead>
  <tbody>
    {#each calls as call (callKey(call))}
      <tr>
        <td class="nowrap">
          <button type="button" class="link" title="Details of this call" onclick={() => onopen(call)}>
            {formatCallTime(call.time, now)}
          </button>
        </td>
        {#if !compact}
          <td class="caller">
            {#if call.caller_kind === "virtual_key"}
              <a href={keyHref(keyPath(call.caller), call.gateway)}>{call.caller}</a>
            {:else}
              <span class="mono id" title={call.caller}>{call.caller}</span>
            {/if}
            <div class="small muted">{callerKindName(call.caller_kind)} · {call.cost_center || "no cost centre"}</div>
          </td>
        {/if}
        {#if showGateway}<td class="nowrap">{gatewayLabel(gateways.list, call.gateway)}</td>{/if}
        <td class="nowrap">
          <span class="mono" title={call.real_model && call.real_model !== call.model ? `served by ${call.real_model}` : undefined}
            >{call.model}</span
          >
          {#if call.unpriced}<span class="chip tone-warn" title="No price in the gateway's catalog, recorded at {formatZero()}">no price</span>{/if}
        </td>
        <td class="nowrap">{call.client}</td>
        <td class="num nowrap">{formatTokens(call.tokens.input)} / {formatTokens(call.tokens.output)}</td>
        <td class="num">{formatAmount(call.cost)}</td>
        <td>
          {#if call.status === null}–{:else}<Tone tone={statusTone(call.status)} label={String(call.status)} />{/if}
        </td>
        <td class="num nowrap">{formatDuration(call.duration_ms)}</td>
        <td>
          {#if call.trace_url}
            <a
              href={call.trace_url}
              target="_blank"
              rel="noopener noreferrer"
              class="trace"
              aria-label="Trace of the call at {formatCallTime(call.time, now)}"
              title="Open the trace"><ExternalLink size={14} /></a
            >
          {:else}
            –
          {/if}
        </td>
      </tr>
    {:else}
      <tr><td colspan={columns} class="empty-cell">{@render empty()}</td></tr>
    {/each}
  </tbody>
</table>

<style>
  .link {
    padding: 0;
    border: 0;
    background: transparent;
    color: var(--primary-text);
    font: inherit;
    cursor: pointer;
    text-align: left;
  }

  .link:hover {
    text-decoration: underline;
  }

  .caller {
    white-space: nowrap;
  }

  .calls th,
  .calls td {
    padding-left: 10px;
    padding-right: 10px;
  }

  .calls th:first-child,
  .calls td:first-child {
    padding-left: 16px;
  }

  .calls th:last-child,
  .calls td:last-child {
    padding-right: 16px;
  }

  .id {
    display: inline-block;
    max-width: 14ch;
    overflow: hidden;
    text-overflow: ellipsis;
    vertical-align: bottom;
  }

  .trace {
    display: inline-flex;
    align-items: center;
    gap: 4px;
  }
</style>

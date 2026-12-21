<script lang="ts">
  import ExternalLink from "@lucide/svelte/icons/external-link";
  import { callerKindName, formatCallTime, formatDuration, statusTone } from "../lib/calls";
  import { formatCount } from "../lib/format";
  import { gatewayLabel, keyHref } from "../lib/gateways";
  import { gateways } from "../lib/gateways.svelte";
  import { keyPath } from "../lib/links";
  import { metadataEntries } from "../lib/metadata";
  import { formatAmount, formatZero } from "../lib/money";
  import type { Call } from "../lib/types";
  import Dialog from "./Dialog.svelte";
  import Tone from "./Tone.svelte";

  let { call, now, onclose }: { call: Call; now: Date; onclose: () => void } = $props();

  const split = $derived(call.cost_by_direction);
  const uncached = $derived(Math.max(call.tokens.input - call.tokens.cache_read - call.tokens.cache_write, 0));
</script>

<Dialog title="Call at {formatCallTime(call.time, now)}" drawer {onclose}>
  {#snippet children()}
    <dl class="desc">
      <dt>Time</dt>
      <dd class="mono">{call.time}</dd>
      <dt>Caller</dt>
      <dd>
        <span class="chip">{callerKindName(call.caller_kind)}</span>
        {#if call.caller_kind === "virtual_key"}
          <a href={keyHref(keyPath(call.caller), call.gateway)}>{call.caller}</a>
        {:else}
          <span class="mono">{call.caller}</span>
        {/if}
      </dd>
      {#if gateways.several}
        <dt>Gateway</dt>
        <dd>{gatewayLabel(gateways.list, call.gateway)}</dd>
      {/if}
      <dt>Cost centre</dt>
      <dd>{call.cost_center || "–"}</dd>
      {#if metadataEntries(call.metadata).length}
        <dt>Metadata</dt>
        <dd>
          <span class="chips">
            {#each metadataEntries(call.metadata) as [name, value] (name)}<span class="chip">{name}: {value}</span>{/each}
          </span>
        </dd>
      {/if}
      <dt>Client</dt>
      <dd>{call.client}</dd>
      <dt>Model</dt>
      <dd>
        <span class="mono">{call.model}</span>
        {#if call.real_model && call.real_model !== call.model}
          <div class="small">served by <span class="mono">{call.real_model}</span></div>
        {/if}
      </dd>
      <dt>Status</dt>
      <dd>{#if call.status === null}not recorded{:else}<Tone tone={statusTone(call.status)} label={String(call.status)} />{/if}</dd>
      <dt>Duration</dt>
      <dd>{call.duration_ms === null ? "not recorded" : formatDuration(call.duration_ms)}</dd>
      <dt>Tokens</dt>
      <dd>
        {formatCount(call.tokens.input)} in ({formatCount(uncached)} uncached, {formatCount(call.tokens.cache_read)} cache
        read, {formatCount(call.tokens.cache_write)} cache write) · {formatCount(call.tokens.output)} out
      </dd>
      <dt>Cost</dt>
      <dd>
        {formatAmount(call.cost)}
        {#if call.unpriced}
          <span class="chip tone-warn">no price</span>
          <div class="small">The model had no price in the gateway's catalog; the call is recorded at {formatZero()}.</div>
        {:else if split}
          <div class="small mono">
            input {split.input} · output {split.output} · cache read {split.cache_read} · cache write {split.cache_write}
          </div>
        {:else}
          <div class="small">The gateway logged no cost per direction for this call.</div>
        {/if}
      </dd>
      <dt>Request</dt>
      <dd class="mono">{call.request_id}</dd>
      <dt>Trace</dt>
      <dd>
        {#if call.trace_id}
          <span class="mono">{call.trace_id}</span>
          {#if call.trace_url}
            <div>
              <a href={call.trace_url} target="_blank" rel="noopener noreferrer" class="trace"
                >Open in the tracing UI<ExternalLink size={12} /></a
              >
            </div>
          {/if}
        {:else}
          –
        {/if}
      </dd>
    </dl>
    <p class="small muted none">
      Prompts and answers are not recorded in the journal; they stay in the gateway's traces, if it keeps them.
    </p>
  {/snippet}
</Dialog>

<style>
  .trace {
    display: inline-flex;
    align-items: center;
    gap: 4px;
  }

  .none {
    margin: 0;
  }
</style>

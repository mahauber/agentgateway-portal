<script lang="ts">
  import { formatCount, formatRecent } from "../lib/format";
  import type { Gateway } from "../lib/types";

  let { gateway }: { gateway: Gateway } = $props();
  const now = new Date();
</script>

<div class="okline" role="status">
  <span class="dot {gateway.accepted ? 'tone-ok' : 'tone-bad'}" aria-hidden="true">●</span>
  <span>
    Gateway: policy <code>{gateway.policy}</code>
    {gateway.accepted ? "accepted" : "not accepted"} on <code>{gateway.gateway}</code> listener
    <code>{gateway.listener}</code>{#if !gateway.accepted && gateway.message}: {gateway.message}{/if}
    · {formatCount(gateway.key_entries)} key {gateway.key_entries === 1 ? "entry" : "entries"} loaded · checked
    {formatRecent(gateway.checked_at, now)}
  </span>
</div>
{#each gateway.warnings ?? [] as warning (warning)}
  <div class="okline">
    <span class="dot tone-warn" aria-hidden="true">●</span>
    <span>Route override: {warning}</span>
  </div>
{/each}

<style>
  .dot {
    font-weight: 600;
  }
</style>

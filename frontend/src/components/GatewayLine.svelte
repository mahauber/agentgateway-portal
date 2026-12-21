<script lang="ts">
  import CircleCheck from "@lucide/svelte/icons/circle-check";
  import CircleX from "@lucide/svelte/icons/circle-x";
  import TriangleAlert from "@lucide/svelte/icons/triangle-alert";
  import { formatCount, formatRecent } from "../lib/format";
  import type { Gateway } from "../lib/types";

  let { gateway }: { gateway: Gateway } = $props();
  const now = new Date();
</script>

<div class="okline" role="status">
  {#if gateway.accepted}<CircleCheck size={16} class="tone-ok" />{:else}<CircleX size={16} class="tone-bad" />{/if}
  <span>
    Gateway: policy <code>{gateway.policy}</code>
    {gateway.accepted ? "accepted" : "not accepted"} on <code>{gateway.gateway}</code> listener
    <code>{gateway.listener}</code>{#if !gateway.accepted && gateway.message}: {gateway.message}{/if}
    · {formatCount(gateway.key_entries)} key {gateway.key_entries === 1 ? "entry" : "entries"} loaded · checked
    {formatRecent(gateway.checked_at, now)}
  </span>
</div>
{#each gateway.budget_mode_warnings ?? [] as warning (warning)}
  <div class="okline">
    <TriangleAlert size={16} class="tone-warn" />
    <span>Budget modes: {warning}</span>
  </div>
{/each}
{#each gateway.warnings ?? [] as warning (warning)}
  <div class="okline">
    <TriangleAlert size={16} class="tone-warn" />
    <span>Route override: {warning}</span>
  </div>
{/each}
{#if gateway.intake_warning}
  <div class="okline">
    <TriangleAlert size={16} class="tone-warn" />
    <span>Journal intake: {gateway.intake_warning}</span>
  </div>
{/if}
{#each gateway.token_reference_warnings ?? [] as warning (warning)}
  <div class="okline">
    <TriangleAlert size={16} class="tone-warn" />
    <span>Intake token: {warning}</span>
  </div>
{/each}

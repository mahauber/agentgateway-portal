<script lang="ts">
  import type { Segment } from "../lib/keys";

  let { parts }: { parts: Segment[] } = $props();
</script>

{#each parts as part, i (i)}{#if typeof part === "string"}{part}{:else}<code>{part.code}</code>{/if}{/each}

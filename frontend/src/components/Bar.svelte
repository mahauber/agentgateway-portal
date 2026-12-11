<script lang="ts">
  import { formatPercent } from "../lib/format";
  import { barLevel, barWidth } from "../lib/keys";

  let { percent }: { percent: number | null | undefined } = $props();

  const width = $derived(barWidth(percent));
  const label = $derived(
    percent === null || percent === undefined ? "no budget" : `${Math.floor(percent)} percent of the budget used`,
  );
</script>

<span class="bar">
  <svg class="track" role="img" aria-label={label}>
    <rect class="bg" width="100%" height="8" rx="4" />
    {#if width > 0}
      <rect class="fill {barLevel(percent)}" width="{width}%" height="8" rx="4" />
    {/if}
  </svg>
  <span class="pct" aria-hidden="true">{formatPercent(percent)}</span>
</span>

<style>
  .bar {
    display: flex;
    align-items: center;
    gap: 10px;
    min-width: 170px;
  }

  .track {
    flex: 1;
    width: 100px;
    height: 8px;
    display: block;
  }

  .bg {
    fill: var(--track);
  }

  .fill {
    fill: var(--blue);
  }

  .fill.warn {
    fill: var(--amber-bar);
  }

  .fill.bad {
    fill: var(--red);
  }

  .pct {
    width: 54px;
    white-space: nowrap;
    text-align: right;
    font-variant-numeric: tabular-nums;
    font-weight: 600;
    font-size: 14px;
  }
</style>

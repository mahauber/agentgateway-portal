<script lang="ts">
  import { formatDayMonth } from "../lib/format";
  import { chargedOn, DIRECTIONS, type Line, otherDay, warning } from "../lib/models";
  import { formatPrice } from "../lib/money";

  let { entry }: { entry: Line } = $props();

  const price = $derived(entry.price);
</script>

{#if entry.note || !price}
  <td colspan="4" class="num muted">{entry.note}</td>
  <td class="nowrap">{price ? formatDayMonth(price.last_call) : ""}</td>
{:else}
  {#each DIRECTIONS as direction (direction)}
    {@const cell = price[direction]}
    <td class="num nowrap">
      {#if !cell}
        <span class="muted">–</span>
      {:else}
        {#if cell.in_input}<span class="muted">in input</span>{:else}{formatPrice(cell.per_million)}{/if}
        {#if otherDay(price, cell)}<div class="small">{otherDay(price, cell)}</div>{/if}
      {/if}
    </td>
  {/each}
  <td>
    <span class="nowrap">{formatDayMonth(chargedOn(price))}</span>
    {#if warning(price)}<div class="small warn-text">{warning(price)}</div>{/if}
  </td>
{/if}

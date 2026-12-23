<script lang="ts">
  import type { Snippet } from "svelte";
  import { budgetKey, budgetLabel } from "../lib/budgets";
  import { formatAmount } from "../lib/money";
  import type { Budget } from "../lib/types";
  import Bar from "./Bar.svelte";

  let {
    budgets,
    action,
    note,
    usedUp = "Used up",
  }: { budgets: Budget[]; action?: Snippet<[Budget]>; note?: Snippet<[Budget]>; usedUp?: string } = $props();
</script>

<div class="scroll">
  <table class="small">
    <thead>
      <tr>
        <th scope="col">Budget</th>
        <th scope="col">Used</th>
        <th scope="col" class="num">Amount</th>
        <th scope="col" class="num">Left</th>
        {#if action}<th scope="col"><span class="sr-only">Actions</span></th>{/if}
      </tr>
    </thead>
    <tbody>
      {#each budgets as b (budgetKey(b))}
        <tr>
          <td>
            {budgetLabel(b)}{@render note?.(b)}
            {#if b.carried}
              <div class="small muted">Tier changed: includes {formatAmount(b.carried)} used in another tier this month</div>
            {/if}
          </td>
          <td>
            <Bar percent={b.percent} />
            <span class="small muted">{formatAmount(b.used)}</span>
            {#if b.used_up}<br /><span class="small tone-bad">{usedUp}</span>{/if}
          </td>
          <td class="num">{formatAmount(b.amount)}</td>
          <td class="num">{formatAmount(b.remaining)}</td>
          {#if action}<td class="act">{@render action(b)}</td>{/if}
        </tr>
      {/each}
    </tbody>
  </table>
</div>

<style>
  .act {
    text-align: right;
    white-space: nowrap;
  }
</style>

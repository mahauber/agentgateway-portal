<script lang="ts">
  import ArrowDown from "@lucide/svelte/icons/arrow-down";
  import ArrowUp from "@lucide/svelte/icons/arrow-up";
  import ChevronsUpDown from "@lucide/svelte/icons/chevrons-up-down";
  import { ariaSort, type Sort } from "../lib/sort";

  let {
    label,
    column,
    sort,
    onsort,
    num = false,
  }: { label: string; column: string; sort: Sort | null; onsort: (column: string) => void; num?: boolean } = $props();

  const state = $derived(ariaSort(sort, column));
</script>

<th class:num aria-sort={state}>
  <button type="button" class="sort" class:active={state !== undefined} onclick={() => onsort(column)}>
    {label}
    {#if state === "ascending"}
      <ArrowUp size={14} />
    {:else if state === "descending"}
      <ArrowDown size={14} />
    {:else}
      <ChevronsUpDown size={14} class="idle" />
    {/if}
  </button>
</th>

<style>
  .sort {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    margin: -4px -6px;
    padding: 4px 6px;
    border: 0;
    border-radius: var(--radius-sm);
    background: transparent;
    font: inherit;
    font-weight: 600;
    color: inherit;
    cursor: pointer;
    white-space: nowrap;
  }

  .num .sort {
    flex-direction: row-reverse;
  }

  .sort.active {
    color: var(--primary-text);
  }

  .sort :global(.idle) {
    color: var(--muted);
  }

  @media (hover: hover) {
    .sort:hover {
      background: var(--hover);
    }
  }
</style>

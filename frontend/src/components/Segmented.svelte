<script lang="ts" generics="T extends string | number">
  let {
    label,
    options,
    value = $bindable(),
  }: { label: string; options: { value: T; label: string }[]; value: T } = $props();
</script>

<div role="group" aria-label={label} class="seg">
  {#each options as option (option.value)}
    <button type="button" aria-pressed={value === option.value} onclick={() => (value = option.value)}>
      {option.label}
    </button>
  {/each}
</div>

<style>
  .seg {
    display: flex;
    max-width: 100%;
    border: 1px solid var(--control);
    border-radius: 6px;
    overflow: hidden;
    background: var(--surface);
  }

  button {
    flex: none;
    min-height: 44px;
    padding: 0 14px;
    border: 0;
    background: var(--surface);
    font: inherit;
    color: var(--text);
    cursor: pointer;
  }

  button[aria-pressed="true"] {
    background: var(--selected);
    font-weight: 600;
  }

  button:focus-visible {
    outline-offset: -3px;
  }
</style>

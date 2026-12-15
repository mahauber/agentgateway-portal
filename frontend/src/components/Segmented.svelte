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
    gap: 2px;
    padding: 2px;
    border: 1px solid var(--control);
    border-radius: var(--radius);
    overflow: hidden;
    background: var(--bg);
  }

  button {
    flex: none;
    min-height: 30px;
    padding: 0 12px;
    border: 0;
    border-radius: var(--radius-sm);
    background: transparent;
    font: inherit;
    color: var(--text);
    cursor: pointer;
  }

  button[aria-pressed="true"] {
    background: var(--surface);
    color: var(--primary-text);
    font-weight: 600;
    box-shadow: 0 0 0 1px var(--line);
  }

  button:focus-visible {
    outline-offset: -2px;
  }

  @media (max-width: 560px) {
    button {
      min-height: 38px;
    }
  }
</style>

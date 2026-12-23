<script lang="ts">
  import X from "@lucide/svelte/icons/x";
  import { candidateKey, KIND_LABELS, quoted, refsOf, withoutId, withoutName } from "../lib/people";
  import type { PersonIds } from "../lib/types";

  let {
    ids,
    names,
    onchange,
  }: { ids: PersonIds; names?: Map<string, string[]>; onchange?: (next: PersonIds) => void } = $props();

  function known(key: string): string {
    const found = names?.get(key) ?? [];
    return found.length ? `known as ${quoted(found)}` : "no name recorded";
  }
</script>

<ul class="ids" aria-label="Confirmed ids and names">
  {#each refsOf(ids) as ref (candidateKey(ref))}
    <li>
      <span class="label">{KIND_LABELS[ref.kind]}</span>
      <span class="value"
        ><span class="mono">{ref.value}</span>{#if ref.issuer}<span class="small">{" "}at {ref.issuer}</span>{/if}{#if names}<span
            class="known">{known(candidateKey(ref))}</span
          >{/if}</span
      >
      {#if onchange}
        <button type="button" class="btn icon" aria-label="Remove {ref.value}" onclick={() => onchange(withoutId(ids, ref))}
          ><X size={16} /></button
        >
      {/if}
    </li>
  {/each}
  {#each ids.names as name (name)}
    <li>
      <span class="label">Name</span>
      <span class="value">{name}</span>
      {#if onchange}
        <button type="button" class="btn icon" aria-label="Remove the name {name}" onclick={() => onchange(withoutName(ids, name))}
          ><X size={16} /></button
        >
      {/if}
    </li>
  {/each}
</ul>

<style>
  .ids {
    margin: 0;
    padding: 0;
    list-style: none;
    border: 1px solid var(--line);
    border-radius: var(--radius);
  }

  li {
    display: grid;
    grid-template-columns: 130px 1fr auto;
    align-items: center;
    gap: 4px 12px;
    min-height: 40px;
    padding: 4px 12px;
  }

  li + li {
    border-top: 1px solid var(--line);
  }

  .value {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .known {
    display: block;
  }

  @media (max-width: 560px) {
    li {
      grid-template-columns: 1fr auto;
    }

    .label {
      grid-column: 1 / -1;
    }
  }
</style>

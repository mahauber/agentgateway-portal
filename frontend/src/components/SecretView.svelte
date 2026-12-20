<script lang="ts">
  import Copy from "@lucide/svelte/icons/copy";
  import { onMount } from "svelte";
  import { formatDate } from "../lib/format";
  import { maskSecret } from "../lib/keys";
  import { formatAmount } from "../lib/money";
  import type { Shown } from "../lib/types";

  let {
    issued,
    baseUrl,
    stored = $bindable(),
    done,
  }: { issued: Shown; baseUrl: string; stored: boolean; done: () => void } = $props();

  let copied = $state("");
  let copyButton: HTMLButtonElement;

  onMount(() => copyButton.focus());

  async function copy() {
    try {
      await navigator.clipboard.writeText(issued.secret);
      copied = "Copied.";
    } catch {
      copied = "Copying failed; select the key and copy it by hand.";
    }
  }
</script>

<div class="card alert warning">
  <div><b>Copy the key now.</b> It is shown only this once and is stored nowhere; the gateway keeps only its hash. If it is lost, rotate the key.</div>
</div>
<div class="secret">
  <span class="value" aria-label="Key">{issued.secret}</span>
  <button type="button" class="btn copy" bind:this={copyButton} onclick={copy}><Copy size={16} />Copy</button>
</div>
<p class="small copied" role="status">{copied}</p>
<div class="field">
  <span class="label strong">Use it with an OpenAI-compatible client</span>
  <pre class="pre">export OPENAI_BASE_URL={baseUrl}
export OPENAI_API_KEY={maskSecret(issued.secret)}</pre>
</div>
<div class="small">
  Active at the gateway in about a second · models
  {#each issued.key.models as model, i (model)}{i ? ", " : ""}<code>{model}</code>{/each}
  {#if issued.key.monthly_budget}· {formatAmount(issued.key.monthly_budget)} per month{/if}
  {#if issued.key.expires}· until {formatDate(issued.key.expires)}{/if}
</div>
<div class="actions">
  <label class="check"><input type="checkbox" bind:checked={stored} />I have stored the key</label>
  <button type="button" class="primary" disabled={!stored} onclick={done}>Done</button>
</div>

<style>
  .warning {
    padding: 14px 16px;
  }

  .secret {
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 14px 16px;
    border: 2px dashed var(--primary-text);
    border-radius: var(--radius-lg);
    background: var(--selected);
    font-family: var(--mono);
    font-size: 15px;
    word-break: break-all;
  }

  .value {
    flex: 1;
    user-select: all;
  }

  .copy {
    padding: 0 12px;
    font-family: var(--sans);
  }

  .copied {
    margin: -12px 0 0;
    min-height: 0;
  }

  .copied:empty {
    display: none;
  }
</style>

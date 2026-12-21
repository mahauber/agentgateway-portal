<script lang="ts">
  import ExternalLink from "@lucide/svelte/icons/external-link";
  import TriangleAlert from "@lucide/svelte/icons/triangle-alert";
  import { formatCount, formatDateTime } from "../lib/format";
  import { formatZero } from "../lib/money";
  import type { PriceLoss } from "../lib/types";

  const CATALOG_DOCS = "https://github.com/mahauber/agentgateway-portal/blob/main/docs/gateway.md#a-price-catalog-that-fails-to-parse";

  let { losses, ofKey = false }: { losses: PriceLoss[]; ofKey?: boolean } = $props();
</script>

{#if losses.length}
  <section class="card notice attention" aria-labelledby="price-losses">
    <div class="alert-row">
      <TriangleAlert size={16} class="tone-warn" />
      <div class="alert-text">
        <h2 id="price-losses">
          {losses.length === 1 ? "A model lost its price" : `${losses.length} models lost their price`}
        </h2>
        {#each losses as loss (`${loss.model}\n${loss.real_model}`)}
          <div>
            <b>{loss.model}</b>{#if loss.real_model && loss.real_model !== loss.model}&nbsp;(<span class="mono"
                >{loss.real_model}</span
              >){/if}
            had a price until {formatDateTime(loss.last_priced)} UTC; {formatCount(loss.unpriced_calls)}
            {loss.unpriced_calls === 1 ? "call" : "calls"}{ofKey ? " of this key" : ""} since then
            {loss.unpriced_calls === 1 ? "has" : "have"} none and {loss.unpriced_calls === 1 ? "was" : "were"} recorded
            at {formatZero()}.
          </div>
        {/each}
        <div class="small">
          Check the gateway's price catalog: when agentgateway cannot parse it, it falls back to its built-in catalog
          and says so only in the proxy log.
          <a href={CATALOG_DOCS} target="_blank" rel="noopener noreferrer">How to check it <ExternalLink size={12} /></a>
        </div>
      </div>
    </div>
  </section>
{/if}

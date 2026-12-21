<script lang="ts">
  import { errorMessage } from "../lib/api";
  import { parseAmount } from "../lib/budgets";
  import { compareAmounts, currency, formatZero } from "../lib/money";
  import { targetLabel } from "../lib/requests";
  import type { RaiseTarget } from "../lib/types";
  import Dialog from "./Dialog.svelte";

  let {
    target,
    send,
    onclose,
    onsent,
  }: {
    target: RaiseTarget;
    send: (amount: string, reason: string) => Promise<unknown>;
    onclose: () => void;
    onsent: () => void;
  } = $props();

  const uid = Math.random().toString(36).slice(2);
  let amount = $state("");
  let reason = $state("");
  let errors: Record<string, string> = $state({});
  let failure = $state("");
  let busy = $state(false);

  async function submit(event: SubmitEvent, close: () => void) {
    event.preventDefault();
    const out: Record<string, string> = {};
    const value = parseAmount(amount);
    if (value === null) out.amount = `Enter an amount in ${currency()} with at most five decimals.`;
    else if (compareAmounts(value, "0") <= 0) out.amount = `Ask for more than ${formatZero()}.`;
    if (!reason.trim()) out.reason = "Say what you need it for.";
    errors = out;
    failure = "";
    if (Object.keys(out).length) return;
    busy = true;
    try {
      await send(parseAmount(amount) ?? "", reason.trim());
      close();
      onsent();
    } catch (error) {
      failure = errorMessage(error);
    } finally {
      busy = false;
    }
  }
</script>

<Dialog title="Request more: {targetLabel(target)}" narrow {onclose}>
  {#snippet children(close)}
    <form class="stack" novalidate onsubmit={(e) => submit(e, close)}>
      <div>
        An admin sees your request and grants it for the rest of this month, perhaps less than you ask for, or declines it
        with a reason. You see the answer here on My usage.
      </div>
      <div class="field">
        <label class="label strong" for="amount-{uid}">Amount ({currency()})</label>
        <input
          id="amount-{uid}"
          class="input"
          inputmode="decimal"
          bind:value={amount}
          aria-invalid={errors.amount ? "true" : undefined}
          aria-describedby="amount-hint-{uid}"
        />
        <span id="amount-hint-{uid}" class={errors.amount ? "error-text" : "small muted"}>
          {errors.amount ?? "More for this month only; the budget starts afresh next month."}
        </span>
      </div>
      <div class="field">
        <label class="label strong" for="reason-{uid}">Reason</label>
        <input
          id="reason-{uid}"
          class="input"
          bind:value={reason}
          maxlength="500"
          aria-invalid={errors.reason ? "true" : undefined}
          aria-describedby="reason-hint-{uid}"
        />
        <span id="reason-hint-{uid}" class="error-text">{errors.reason ?? ""}</span>
      </div>
      {#if failure}<div class="card alert" role="alert">{failure}</div>{/if}
      <div class="actions">
        <button type="button" class="btn" onclick={close}>Cancel</button>
        <button type="submit" class="primary" disabled={busy}>Send request</button>
      </div>
    </form>
  {/snippet}
</Dialog>

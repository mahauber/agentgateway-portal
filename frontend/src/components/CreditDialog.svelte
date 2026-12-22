<script lang="ts">
  import { untrack } from "svelte";
  import { ApiError, errorMessage } from "../lib/api";
  import { isCostCentrePot, parseAmount } from "../lib/budgets";
  import { compareAmounts, currency, formatAmount, formatZero } from "../lib/money";
  import { targetLabel } from "../lib/requests";
  import type { BudgetRaise, BudgetRequest, NewRaise, RaiseTarget } from "../lib/types";
  import Dialog from "./Dialog.svelte";

  let {
    target,
    request = null,
    used = null,
    credit,
    onclose,
    ondone,
  }: {
    target: RaiseTarget;
    request?: BudgetRequest | null;
    used?: string | null;
    credit: (input: NewRaise, idempotencyKey: string) => Promise<{ raise: BudgetRaise }>;
    onclose: () => void;
    ondone: () => void;
  } = $props();

  const uid = Math.random().toString(36).slice(2);
  let amount = $state(untrack(() => request?.amount ?? ""));
  let reason = $state("");
  let errors: Record<string, string> = $state({});
  let failure = $state("");
  let busy = $state(false);
  let done: BudgetRaise | null = $state(null);
  let attempt = crypto.randomUUID();

  const title = $derived(`${request ? "Grant" : "Credit"}: ${targetLabel(target)}`);

  function check(): Record<string, string> {
    const out: Record<string, string> = {};
    const value = parseAmount(amount);
    if (value === null) out.amount = `Enter an amount in ${currency()} with at most five decimals.`;
    else if (compareAmounts(value, "0") <= 0) out.amount = `Credit more than ${formatZero()}.`;
    else if (request && compareAmounts(value, request.amount) > 0)
      out.amount = `Grant at most the ${formatAmount(request.amount)} requested.`;
    const less = request !== null && value !== null && compareAmounts(value, request.amount) < 0;
    if (!reason.trim() && (!request || less)) out.reason = less ? "Say why you grant less than requested." : "A reason is required.";
    return out;
  }

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    errors = check();
    failure = "";
    if (Object.keys(errors).length) return;
    busy = true;
    try {
      const input: NewRaise = { amount: parseAmount(amount) ?? "", reason: reason.trim() };
      if (request) input.request_id = request.id;
      else input.target = target;
      done = (await credit(input, attempt)).raise;
      ondone();
    } catch (error) {
      failure = errorMessage(error);
      if (error instanceof ApiError && (error.code === "credit_failed" || error.code === "credit_unknown")) ondone();
      if (error instanceof ApiError && error.code !== "credit_unknown") attempt = crypto.randomUUID();
    } finally {
      busy = false;
    }
  }
</script>

<Dialog {title} narrow {onclose}>
  {#snippet children(close)}
    {#if done}
      <div class="stack" role="status">
        <div>
          Credited <strong>{formatAmount(done.amount)}</strong> for the rest of {done.month}.
          {#if done.capped}
            That is less than the {formatAmount(done.requested)} asked for: the counter stood at {formatAmount(done.counter)},
            and a credit never takes it below zero.
          {/if}
          {#if done.used_up}The budget is still used up.{:else if done.remaining}{formatAmount(done.remaining)} left this month.{/if}
        </div>
        <div class="actions">
          <button type="button" class="primary" onclick={close}>Done</button>
        </div>
      </div>
    {:else}
      <form class="stack" novalidate onsubmit={submit}>
        <div>
          {#if request}
            {request.requester.name} asks for {formatAmount(request.amount)}: “{request.reason}”.
          {/if}
          {#if isCostCentrePot(target.entries ?? [])}This budget is shared: it counts everyone in the cost centre.{/if}
          A credit lowers this month's counter at the rate limit service; it ends with the month. It is capped by what the
          counter stands at{#if used}, now {formatAmount(used)}{/if}.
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
          <span id="amount-hint-{uid}" class="error-text">{errors.amount ?? ""}</span>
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
          <button type="submit" class="primary" disabled={busy}>{request ? "Grant" : "Credit"}</button>
        </div>
      </form>
    {/if}
  {/snippet}
</Dialog>

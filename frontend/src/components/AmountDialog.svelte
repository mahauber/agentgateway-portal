<script lang="ts">
  import { untrack } from "svelte";
  import { ApiError, errorMessage } from "../lib/api";
  import { amountError, dimensionLabel, parseAmount, valuesLabel } from "../lib/budgets";
  import { currency, formatAmount } from "../lib/money";
  import type { AmountChange, BudgetAmount, BudgetDimension } from "../lib/types";
  import Dialog from "./Dialog.svelte";

  let {
    dimension,
    current,
    remove = false,
    max,
    save,
    onclose,
    onsaved,
  }: {
    dimension: BudgetDimension;
    current: BudgetAmount | null;
    remove?: boolean;
    max: string;
    save: (change: AmountChange) => Promise<unknown>;
    onclose: () => void;
    onsaved: () => void;
  } = $props();

  const uid = Math.random().toString(36).slice(2);
  const fixed = untrack(() => current !== null);
  const named = untrack(() => dimension.entries.slice(0, dimension.max_values));
  let values: string[] = $state(untrack(() => named.map((_, i) => current?.values[i] ?? "")));
  let amount = $state(untrack(() => (current && current.source === "portal" ? current.amount : "")));
  let reason = $state("");
  let errors: Record<string, string> = $state({});
  let failure = $state("");
  let busy = $state(false);

  const title = $derived(
    remove
      ? `Remove the amount of ${valuesLabel(dimension, current?.values ?? [])}?`
      : `${fixed ? "Change" : "Set"} an amount: ${dimensionLabel(dimension)}`,
  );

  function filled(): string[] {
    const trimmed = values.map((v) => v.trim());
    const last = trimmed.findLastIndex((v) => v !== "");
    return trimmed.slice(0, last + 1);
  }

  function check(): Record<string, string> {
    const out: Record<string, string> = {};
    const v = filled();
    if (v.some((x) => x === "")) out.values = "Fill the values from the first one on; leave out only the last ones.";
    if (v.some((x) => x.includes("*"))) out.values = "A value must not contain *.";
    if (!remove) {
      const e = amountError(amount, max);
      if (e) out.amount = e;
    }
    if (!reason.trim()) out.reason = "A reason is required.";
    return out;
  }

  async function submit(event: SubmitEvent, close: () => void) {
    event.preventDefault();
    errors = check();
    failure = "";
    if (Object.keys(errors).length) return;
    busy = true;
    try {
      const seen = current && current.source === "portal" ? current.amount : null;
      await save({
        dimension: dimension.id,
        values: fixed ? (current?.values ?? []) : filled(),
        amount: remove ? null : parseAmount(amount),
        seen,
        reason: reason.trim(),
      });
      close();
      onsaved();
    } catch (error) {
      failure =
        error instanceof ApiError && error.status === 409 && error.code === "conflict"
          ? `${error.message} Close the dialog to see the current amount.`
          : errorMessage(error);
    } finally {
      busy = false;
    }
  }
</script>

<Dialog {title} narrow {onclose}>
  {#snippet children(close)}
    <form class="stack" novalidate onsubmit={(e) => submit(e, close)}>
      {#if remove}
        <div>
          The amount set in the portal goes.
          {#if current?.git_amount}The amount from Git, {formatAmount(current.git_amount)}, applies again.{:else}The default of the budget
            applies, if there is one; otherwise there is no limit.{/if}
        </div>
      {:else if dimension.organisation}
        <div>Every call through the gateway counts on this budget. Once it is used up, every call gets 429 until the month ends.</div>
      {:else if !fixed}
        <div>
          Name the value of each entry, or leave out the last ones to set the amount for every value without one of its own.
          {#if dimension.per_person}Each person gets this amount; a person gets more only through a raise.{/if}
        </div>
      {/if}
      {#if !fixed && !dimension.organisation}
        {#each named as entry, i (entry.name)}
          <div class="field">
            <label class="label strong" for="v{i}-{uid}">{entry.label || entry.name}</label>
            <input id="v{i}-{uid}" class="input mono" bind:value={values[i]} placeholder="every other" />
          </div>
        {/each}
        <span class="error-text">{errors.values ?? ""}</span>
      {:else if fixed}
        <div class="small muted">{valuesLabel(dimension, current?.values ?? [])}</div>
      {/if}
      {#if !remove}
        <div class="field">
          <label class="label strong" for="amount-{uid}">Amount a month ({currency()})</label>
          <input
            id="amount-{uid}"
            class="input"
            inputmode="decimal"
            bind:value={amount}
            aria-invalid={errors.amount ? "true" : undefined}
            aria-describedby="amount-hint-{uid}"
          />
          <span id="amount-hint-{uid}" class={errors.amount ? "error-text" : "small muted"}>
            {errors.amount ?? (current?.git_amount || current?.source === "default" ? `From Git: ${formatAmount(current?.git_amount ?? current?.amount)}` : "Applies to the current month at once.")}
          </span>
        </div>
      {/if}
      <div class="field">
        <label class="label strong" for="reason-{uid}">Reason</label>
        <input
          id="reason-{uid}"
          class="input"
          bind:value={reason}
          aria-invalid={errors.reason ? "true" : undefined}
          aria-describedby="reason-hint-{uid}"
        />
        <span id="reason-hint-{uid}" class="error-text">{errors.reason ?? ""}</span>
      </div>
      {#if failure}<div class="card alert" role="alert">{failure}</div>{/if}
      <div class="actions">
        <button type="button" class="btn" onclick={close}>Cancel</button>
        <button type="submit" class={remove ? "danger" : "primary"} disabled={busy}>{remove ? "Remove amount" : "Save amount"}</button>
      </div>
    </form>
  {/snippet}
</Dialog>

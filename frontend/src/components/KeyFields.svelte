<script lang="ts">
  import { untrack } from "svelte";
  import { percentList } from "../lib/alerts";
  import {
    budgetHint,
    channelChoices,
    expiryHint,
    intervalChoices,
    intervalHint,
    type KeyForm,
    type KeyFormErrors,
    maxExpiry,
    minExpiry,
    modeChoices,
  } from "../lib/keyform";
  import { modeLabel, modeText } from "../lib/keys";
  import { CONTACT_KINDS, OWNER_LABELS, OWNER_PLACEHOLDERS } from "../lib/metadata";
  import { currency } from "../lib/money";
  import type { KeyLimits } from "../lib/types";
  import Segmented from "./Segmented.svelte";

  let {
    form = $bindable(),
    errors,
    models,
    costCenters,
    limits,
    listener,
    now,
    isNew,
    beyond = false,
  }: {
    form: KeyForm;
    errors: KeyFormErrors;
    models: string[];
    costCenters: string[];
    limits: KeyLimits;
    listener: string;
    now: Date;
    isNew: boolean;
    beyond?: boolean;
  } = $props();

  const uid = Math.random().toString(36).slice(2);
  const id = (field: string) => `${field}-${uid}`;
  const choices = $derived([...new Set([...models, ...form.models])]);
  const modes = untrack(() => modeChoices(limits, form.mode)).map((m) => ({ value: m, label: modeLabel(m) }));
  const intervals = untrack(() => intervalChoices(limits, form.interval));
  const channels = untrack(() => channelChoices(limits, form.alertChannel));
  const defaultThresholds = $derived(percentList(limits.alert_budget_thresholds ?? []));
</script>

{#if isNew}
  <div class="field">
    <label class="label strong" for={id("name")}>Name</label>
    <input
      id={id("name")}
      class="input"
      autocomplete="off"
      spellcheck="false"
      maxlength="42"
      bind:value={form.name}
      aria-invalid={errors.name ? "true" : undefined}
      aria-describedby={id("name-hint")}
    />
    <span id={id("name-hint")} class="hint">
      {#if errors.name}<span class="error-text">{errors.name}</span>{/if}
      Lowercase letters, digits and dashes. Shown in budgets, the journal and cost data; never reused.
    </span>
  </div>
{/if}
<div class="field">
  <label class="label strong" for={id("purpose")}>Purpose</label>
  <textarea id={id("purpose")} class="area" bind:value={form.purpose}></textarea>
</div>
<fieldset class="field" aria-describedby={id("owner-hint")}>
  <legend class="label strong">Owner</legend>
  <div class="owner" class:group={form.ownerKind === "group"}>
    <select id={id("owner-kind")} class="input" aria-label="Kind of owner" bind:value={form.ownerKind}>
      {#each CONTACT_KINDS as k (k.value)}<option value={k.value}>{k.label}</option>{/each}
    </select>
    <input
      id={id("owner")}
      class="input"
      aria-label={OWNER_LABELS[form.ownerKind]}
      placeholder={OWNER_PLACEHOLDERS[form.ownerKind]}
      autocomplete="off"
      spellcheck="false"
      bind:value={form.ownerAddress}
      aria-invalid={errors.ownerAddress ? "true" : undefined}
    />
    {#if form.ownerKind === "group"}
      <input
        id={id("owner-contact")}
        class="input"
        type="email"
        aria-label="Contact e-mail"
        placeholder="Contact e-mail (optional)"
        autocomplete="off"
        spellcheck="false"
        bind:value={form.ownerContact}
        aria-invalid={errors.ownerContact ? "true" : undefined}
      />
    {/if}
    <input
      id={id("owner-name")}
      class="input"
      aria-label="Owner shown as"
      placeholder="Shown as (optional)"
      autocomplete="off"
      bind:value={form.ownerName}
    />
  </div>
  <span id={id("owner-hint")} class="hint">
    {#if errors.ownerAddress}<span class="error-text">{errors.ownerAddress}</span>{/if}
    {#if errors.ownerContact}<span class="error-text">{errors.ownerContact}</span>{/if}
    Answers for the key: a person's e-mail address or subject at the identity provider, or a group exactly as the
    groups claim carries it (a name, a path such as /platform/search, an object ID, DOMAIN\group or an e-mail address)
    with an optional contact e-mail
  </span>
</fieldset>
<div class="three">
  <div class="field">
    <label class="label strong" for={id("cc")}>Cost centre</label>
    <input
      id={id("cc")}
      class="input"
      list={id("cc-list")}
      autocomplete="off"
      bind:value={form.costCenter}
      aria-invalid={errors.costCenter ? "true" : undefined}
      aria-describedby={id("cc-hint")}
    />
    <datalist id={id("cc-list")}>
      {#each costCenters as cc (cc)}<option value={cc}></option>{/each}
    </datalist>
    <span id={id("cc-hint")} class="error-text">{errors.costCenter ?? ""}</span>
  </div>
  <div class="field">
    <label class="label strong" for={id("budget")}>Monthly budget ({currency()})</label>
    <input
      id={id("budget")}
      class="input"
      inputmode="decimal"
      autocomplete="off"
      bind:value={form.budget}
      aria-invalid={errors.budget ? "true" : undefined}
      aria-describedby={id("budget-hint")}
    />
    <span id={id("budget-hint")} class="hint">
      {#if errors.budget}<span class="error-text">{errors.budget}</span>{:else}{budgetHint(limits)}{/if}
    </span>
  </div>
  <div class="field">
    <label class="label strong" for={id("expires")}>Expires</label>
    <input
      id={id("expires")}
      class="input"
      type="date"
      min={minExpiry(now)}
      max={maxExpiry(now, limits)}
      bind:value={form.expires}
      aria-invalid={errors.expires ? "true" : undefined}
      aria-describedby={id("expires-hint")}
    />
    <span id={id("expires-hint")} class="hint">
      {#if errors.expires}<span class="error-text">{errors.expires}</span>{:else if beyond}<span class="warn-text"
          >Later than the maximum lifetime allows. {expiryHint(now, limits)}</span
        >{:else}{expiryHint(now, limits)}{/if}
    </span>
  </div>
</div>
{#if Object.keys(form.metadata).length}
  <fieldset class="field" aria-describedby={id("metadata-hint")}>
    <legend class="label strong">Metadata <span class="optional">optional</span></legend>
    <div class="three">
      {#each Object.keys(form.metadata) as name (name)}
        <div class="field">
          <label class="label" for={id(`metadata-${name}`)}>{name}</label>
          <input
            id={id(`metadata-${name}`)}
            class="input"
            autocomplete="off"
            maxlength="128"
            bind:value={form.metadata[name]}
            aria-invalid={errors.metadata?.[name] ? "true" : undefined}
          />
          {#if errors.metadata?.[name]}<span class="error-text">{errors.metadata[name]}</span>{/if}
        </div>
      {/each}
    </div>
    <span id={id("metadata-hint")} class="hint">
      In the gateway's access log, the journal and the FOCUS tags <code>agentgateway/&lt;name&gt;</code>
    </span>
  </fieldset>
{/if}
{#if modes.length > 1 || form.mode !== "hard"}
  <div class="two">
    <div class="field">
      <span class="label strong">When the budget is used up</span>
      <Segmented label="Budget mode" options={modes} bind:value={form.mode} />
      <span class="hint">{modeText(form.mode, Number(form.throttle) || null)}</span>
    </div>
    {#if form.mode === "throttle"}
      <div class="field">
        <label class="label strong" for={id("throttle")}>Throttle rate per minute</label>
        <input
          id={id("throttle")}
          class="input"
          inputmode="numeric"
          autocomplete="off"
          bind:value={form.throttle}
          aria-invalid={errors.throttle ? "true" : undefined}
          aria-describedby={id("throttle-hint")}
        />
        <span id={id("throttle-hint")} class="hint">
          {#if errors.throttle}<span class="error-text">{errors.throttle}</span>{:else}Until the month ends or the budget
            is raised{/if}
        </span>
      </div>
    {/if}
  </div>
{/if}
{#if intervals.length > 1}
  <div class="field">
    <span class="label strong">Rotation reminder</span>
    <Segmented label="Rotation reminder" options={intervals} bind:value={form.interval} />
    <span class="hint">{intervalHint(form.interval)}</span>
  </div>
{/if}
{#if channels.length}
  <div class="two">
    <div class="field">
      <label class="label strong" for={id("alert-channel")}>Alert channel <span class="optional">optional</span></label>
      <select id={id("alert-channel")} class="input" bind:value={form.alertChannel} aria-describedby={id("alert-hint")}>
        <option value="">None</option>
        {#each channels as c (c)}<option value={c}>{c}</option>{/each}
      </select>
      <span id={id("alert-hint")} class="hint">
        {form.alertChannel
          ? "Budget thresholds, the expiry and the end of a rotation's overlap, each once a month"
          : "No alerts for this key"}
      </span>
    </div>
    {#if form.alertChannel}
      <div class="field">
        <label class="label strong" for={id("alert-thresholds")}
          >Alert thresholds (%) <span class="optional">optional</span></label
        >
        <input
          id={id("alert-thresholds")}
          class="input"
          inputmode="numeric"
          autocomplete="off"
          placeholder={(limits.alert_budget_thresholds ?? []).join(", ")}
          bind:value={form.alertThresholds}
          aria-invalid={errors.alertThresholds ? "true" : undefined}
          aria-describedby={id("alert-thresholds-hint")}
        />
        <span id={id("alert-thresholds-hint")} class="hint">
          {#if errors.alertThresholds}<span class="error-text">{errors.alertThresholds}</span>{:else}Shares of the
            monthly budget; empty: {defaultThresholds}{/if}
        </span>
      </div>
    {/if}
  </div>
{/if}
<fieldset class="field" aria-describedby={id("models-hint")}>
  <legend class="label strong">Models</legend>
  <div class="checks">
    {#each choices as model (model)}
      <label class="check"><input type="checkbox" value={model} bind:group={form.models} /><span class="mono">{model}</span></label>
    {/each}
  </div>
  <span id={id("models-hint")} class="hint">
    {#if errors.models}<span class="error-text">{errors.models}</span>{/if}
    From the AgentgatewayModels on listener <code>{listener}</code>
    {#if form.models.includes("*")}
      <span class="warn-text"
        ><code>*</code> admits every model, also those added later; a model without a price in the gateway's catalog is
        free for this key.</span
      >
    {/if}
  </span>
</fieldset>
<div class="two">
  <div class="field">
    <label class="label strong" for={id("rpm")}>Requests per minute <span class="optional">optional</span></label>
    <input
      id={id("rpm")}
      class="input"
      inputmode="numeric"
      autocomplete="off"
      bind:value={form.rpm}
      aria-invalid={errors.rpm ? "true" : undefined}
      aria-describedby={id("rpm-hint")}
    />
    <span id={id("rpm-hint")} class="hint">
      {#if errors.rpm}<span class="error-text">{errors.rpm}</span>{:else}Empty: no limit{/if}
    </span>
  </div>
  <div class="field">
    <label class="label strong" for={id("tpm")}>Tokens per minute <span class="optional">optional</span></label>
    <input
      id={id("tpm")}
      class="input"
      inputmode="numeric"
      autocomplete="off"
      bind:value={form.tpm}
      aria-invalid={errors.tpm ? "true" : undefined}
      aria-describedby={id("tpm-hint")}
    />
    <span id={id("tpm-hint")} class="hint">
      {#if errors.tpm}<span class="error-text">{errors.tpm}</span>{:else}Empty: no limit{/if}
    </span>
  </div>
</div>

<style>
  .three {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    gap: 16px;
    align-items: start;
  }

  .owner {
    display: grid;
    grid-template-columns: 150px 1fr 1fr;
    gap: 8px;
  }

  .owner.group {
    grid-template-columns: 150px 1fr 1fr 1fr;
  }

  .two {
    display: grid;
    grid-template-columns: repeat(2, 1fr);
    gap: 16px;
    align-items: start;
  }

  fieldset {
    margin: 0;
    padding: 0;
    border: 0;
  }

  legend {
    padding: 0;
    margin-bottom: 4px;
  }

  .optional {
    font-weight: 400;
    color: var(--muted);
    font-size: 13px;
  }

  .error-text:empty {
    display: none;
  }

  @media (max-width: 560px) {
    .three,
    .owner,
    .two {
      grid-template-columns: 1fr;
    }
  }
</style>

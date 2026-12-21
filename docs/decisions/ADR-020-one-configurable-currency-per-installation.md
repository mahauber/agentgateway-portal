# ADR-020: One configurable currency per installation

## Status

Accepted

Amends [ADR-005](ADR-005-key-budgets-through-the-rate-limit-service.md) and
[ADR-016](ADR-016-budget-amounts-in-configmaps-rendered-for-the-rate-limit-service.md), whose
budgets were amounts in euro: they are amounts in the installation's currency, and
`keys.unitsPerEuro` is `keys.unitsPerCurrencyUnit`. Amends
[ADR-007](ADR-007-focus-as-the-export-format.md): `BillingCurrency` is that currency.

## Date

2026-12-20

## Context

agentgateway logs a call's cost as a number without a currency, priced from its model catalog. Its
built-in catalog holds USD list prices ("Values are USD per 1M tokens", `ui/src/pages/Costs.tsx`
at v1.8.1); a catalog of an installation's own is in whatever currency its rates are written in.
The portal assumed euro everywhere: the UI formatted every amount with `EUR`, budgets were
described in euro, alert texts wrote `€`, and only the export's `BillingCurrency` could be set,
`EUR` by default. An installation on the built-in catalog saw USD amounts with a euro sign, and one
whose catalog was in GBP or CHF had no way to show its currency.
RFC [#189](https://github.com/mahauber/agentgateway-portal/issues/189), accepted by the owner, takes
over the naming part of [#103](https://github.com/mahauber/agentgateway-portal/issues/103).

## Decision

- **One setting names the currency for the whole installation.** `currency` (`CURRENCY`, ISO 4217
  in capital letters, default `USD`) is the currency of every gateway's price catalog, in the
  portal's own cluster or another. Every amount the portal shows, every budget, the alert texts and
  `BillingCurrency` of the FOCUS export are in it.
- **Nothing is converted.** The portal never adds amounts of different currencies, because there
  is only one. There are no `PricingCurrency…` columns: FOCUS 1.5 makes them conditional on pricing
  and billing currencies that differ, which never happens without conversion.
- **The currency is not stored with the data.** The journal keeps the catalog's cost as it came, in
  the columns `cost_eur…`, whose names stay for the platform's database (migrations 001 and 002). A
  change of `currency` relabels past months; the docs say to choose it once at installation.
- **The names lose the euro.** `focus.billingCurrency` and `keys.unitsPerEuro` become `currency`
  and `keys.unitsPerCurrencyUnit`, `FOCUS_BILLING_CURRENCY` and `BUDGET_UNITS_PER_EURO` become
  `CURRENCY` and `BUDGET_UNITS_PER_CURRENCY_UNIT`, at once and without deprecation, before 1.0.0.
  The chart's schema refuses the old keys, and the binary refuses to start while an old variable is
  set, so no installation switches to `USD` unnoticed.
- **The API carries the currency once.** `GET /api/v1/me` answers `currency`; amounts stay decimal
  strings without a currency in every other route, and `GET /costs/summary` keeps its own
  `currency`. The webhook body of the rule `budget` gains `currency` next to `spend` and
  `monthly_budget`.
- **The UI formats with the currency's symbol and fraction digits** (`Intl.NumberFormat` with
  `currencyDisplay: "narrowSymbol"`), with up to five decimals below the smallest unit as before;
  the budget fields name the code, and a budget may be typed with the symbol or code in front. Alert
  texts write the code after each amount.

## Rationale

- The built-in catalog is in USD, so `USD` is the default that is right for an installation that
  configures no prices; `EUR` kept the wrong sign there, and no default would make every
  installation set a value.
- A currency per gateway would split every sum across gateways (cost summary, Usage, an export
  without a gateway filter) by currency, for a case nobody asked for.
- `/me` is loaded once at start; a currency in every response with amounts, or a route of its own,
  adds API surface for one value per installation.
- Renaming at once keeps one name per setting until 1.0.0; a deprecation would keep two.

## Alternatives considered

- **Conversion between a price currency and a billing currency with monthly rates** (the original
  scope of #103): needs stored rates per daily sum and the conditional FOCUS `PricingCurrency…`
  columns, and is not needed while every gateway prices in one currency. Left for a later RFC.
- **Keeping the names and documenting that "euro" means the configured currency**: cheapest, but
  the names stay misleading.
- **Default `EUR`, or no default**: see the rationale.

## Consequences

- A pre-1.0 breaking change of two Helm values and two variables, named under `Changed` in
  `CHANGELOG.md` with the steps, and recorded as an exception in
  [compatibility.md](../compatibility.md). Installations that relied on the export's default `EUR`
  set `currency: EUR`; a downgrade needs the old keys back in the values.
- No journal migration and no change of the FOCUS views. The views still default to `EUR` when a
  client other than the portal reads them without setting `agentgateway_portal.billing_currency`,
  so `superset/focus-reader.sql` sets it on the role `focus_reader` from its psql variable
  `currency` ([superset.md](../superset.md)).
- Gateways in other clusters must price in the same currency; the portal cannot check that, and
  [gateway.md](../gateway.md#currency) says so.
- `test/kind` and the demo price in EUR and set `currency: EUR`; `mise run test:e2e-real` runs with
  the default `USD`.

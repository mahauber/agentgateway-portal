# agentgateway-portal v1: design

Approved by the owner on 2026-12-11. A change to this design needs the owner's word; the reasons
behind the main decisions are in [docs/decisions/](decisions/).

## Product

A standalone product for any agentgateway (>= 1.8.0) in **Kubernetes mode** (controller + CRDs).
GitHub `mahauber/agentgateway-portal` (private for now), licence Apache-2.0, UI and docs in
English.

Two jobs:

1. **Virtual key management, admin-only in v1**: issue, edit, rotate, revoke, expire; a key is
   shown once.
2. **Cost data**: record every priced model call from the gateway's OTLP access log in Postgres
   (the "journal") and export it as **FOCUS 1.4** (CSV, Parquet) for other tools.

Not in v1: self-service, approval flow, per-key routing or guardrails, multi-cluster, own
analytics beyond the screens listed under UI, OpenCost plugin (after v1), budget raises.

Why it exists: the agentgateway maintainers said in issue #2665 (July 2026) that a writable UI is
not planned for Kubernetes mode and that analytics is not on the roadmap; Solo Enterprise sells
this commercially. `kevin-shelaga/agentgateway-console` is a CRD CRUD UI whose "API keys" are
upstream provider credentials, not consumer keys; there is no overlap.

## Architecture

- **One Go binary, one process, one image**: `cmd/agentgateway-portal`. The Svelte 5 frontend is
  embedded with `go:embed`. Listeners: `:8080` UI and JSON API, `:4318` OTLP/HTTP `/v1/logs`
  (journal intake), `:9090` metrics, `/healthz`, `/readyz`. A NetworkPolicy separates the ports
  (OTLP only from the collector or the gateway).
- **Kubernetes objects are the source of truth for keys** (Helm-style: data in labelled objects).
  No CRD, no separate controller. Postgres holds the journal and the sessions only.
- **controller-runtime** for a cached client (restricted to the keys namespace) and a background
  loop with **leader election** (Lease) for cleanup.
- Generic **OIDC** sign-in (authorization code flow with PKCE); admin from a configurable claim
  (path and value).
- Language: **Go**, not Rust. Logic races are handled by `resourceVersion` optimistic
  concurrency, the Lease, Postgres constraints and tests that run actions concurrently;
  `go test -race` everywhere.

## Verified on kind with agentgateway 1.8.0 (2026-12-11)

- A new labelled Secret, a metadata change and a deletion take effect at the gateway within about
  one second, without a restart.
- Foreign labels and annotations on a key Secret are ignored.
- `limitOverride: '{"unit":"minute","requestsPerUnit": int(apiKey.limit)}'` on a global rate
  limit descriptor reads key metadata (3 calls, then 429, although the service config said 1000).
- `apiKeyAuthentication.secretSelector` reads Secrets **only from the policy's namespace**.
- A policy reads keys from exactly one of `secretRef`, `secretSelector`, `configMapSelector`.
- Secret entry format: data key = arbitrary id; value = JSON
  `{"keyHash":"sha256:<hex>","metadata":{…}}` (a raw `key` is also allowed in Secrets; the portal
  never stores raw keys).

## Key storage

Keys namespace: configurable (`keys.namespace`); it must be the namespace of the
AgentgatewayPolicy.

### Key Secret

Name `vk-<name>-<generation>`, generation starting at 1.

- labels: the selector label (configurable, default `agentgateway-portal.dev/key: "true"`),
  `agentgateway-portal.dev/name: <name>`, `agentgateway-portal.dev/generation: "<n>"`,
  `app.kubernetes.io/managed-by: agentgateway-portal`
- annotations: `agentgateway-portal.dev/purpose`, `agentgateway-portal.dev/created-by`,
  `agentgateway-portal.dev/created-at`, `agentgateway-portal.dev/reason`
- exactly one data entry, key `<name>`, value:

  ```json
  {"keyHash":"sha256:<hex>","metadata":{"name":"<name>","models":["low","medium"],"issued":"<RFC3339>","expires":"<RFC3339>","cost_center":"CC-1001","monthly_budget_units":1500000,"requests_per_minute":60,"tokens_per_minute":200000}}
  ```

  Optional fields are omitted when unset. Budget units = euro × `budgets.unitsPerEuro` (default
  100000, matching a cost expression `math.round(cost * 100000)`).

Life cycle:

- **Rotation**: a new Secret of generation n+1 with the **same `metadata.name`**, models, budget
  and expiry; the old generation's `metadata.expires` is set to now + overlap (0, 1, 7 or 14 days;
  default 7). The same name keeps the same budget counter and the same journal caller.
- **Revoke**: delete the Secret of every generation.
- **Names**: `^[a-z0-9]([a-z0-9-]{0,40}[a-z0-9])?$`, never reused: a name is taken while any
  revision of it exists.
- **Key value**: `vk-` + base64url of 32 bytes from `crypto/rand`; shown once in the API response
  of create and rotate, never logged, never stored, sent with `Cache-Control: no-store`.
- Secrets that carry the selector label but no `managed-by` label are listed as "not from
  portal" (read-only in the UI).

### Revision ConfigMap

Name `vk-<name>.v<N>`; no selector label, no hash.

- labels `agentgateway-portal.dev/revision: "true"`, `agentgateway-portal.dev/name: <name>`
- data `revision.json`:

  ```json
  {"revision":N,"time":"…","actor":"admin1","action":"created|updated|rotated|revoked|expired|removed|refused|failed","result":"done|refused|failed","change":{…before/after…},"reason":"…"}
  ```

- Order of writes: the revision first (result `pending`), then the Secret, then the revision
  updated to `done` or `failed`. The key value is returned only when all of them succeeded.
  From the first write on, the sequence no longer follows the request: a client that goes away
  does not stop it, and it runs to the end within 30 seconds.
- Every write action gets a revision, refused and failed ones too.

### Background loop

Runs on the leader only:

- delete key Secrets whose `expires` lies more than `keys.removeAfter` (default 30 days) in the
  past (revision `removed`, actor `system`);
- write an `expired` revision once when a key passes its expiry;
- trim revisions older than `audit.retention` (default 13 months), but keep the newest revision
  of each name.

Limits configured in the values: `keys.maxLifetime` (default 8760h), `keys.maxMonthlyBudget`
(euro), `keys.rotationOverlaps`.

## Gateway side

Shipped as an optional template in the chart and documented as CEL snippets. An
AgentgatewayPolicy on a configured Gateway listener with:

- `apiKeyAuthentication: {mode: <configurable, default Strict>, secretSelector: {matchLabels: <selector>}}`
- the authorization rule
  `("*" in apiKey.models || llm.requestModel in apiKey.models) && request.startTime < timestamp(apiKey.expires)`
- global rate limit descriptors: `virtual_key = apiKey.name`, unit `Tokens`, cost =
  `math.round(<cost> * unitsPerEuro)`, `limitOverride` from `apiKey.monthly_budget_units` (unit
  month); optional `Requests` per minute and `Tokens` per minute descriptors with overrides.
- the access log attributes the journal needs: caller kind, cost centre, `virtual_key`, user
  agent.

The product cannot merge into existing policies (`traffic.rateLimit` and `frontend.http` are one
field each); it either owns the policy for a listener or documents the snippets.

## Journal and FOCUS

- Port the journal of the platform this portal was extracted from (Go,
  tested). Its migrations 001 and 002 must stay compatible, so that the platform's existing
  database carries over. Migration 003 adds cache read and cache write token columns
  (agentgateway 1.8 prices them).
- OTLP/HTTP intake on `:4318/v1/logs`, deduplication by trace and span id (hash fallback), 503
  when Postgres is down so that the collector retries, a metric for `unpriced` records. The OTLP
  decoding is fuzzed.
- FOCUS 1.4 view `focus_v1_4` over `journal_daily`: one row per day, caller, model and token
  direction (input, output, cache read, cache write). Columns at least: `BilledCost`,
  `EffectiveCost`, `ListCost` (= cost), `BillingCurrency` (configured, default EUR),
  `ChargePeriodStart`/`End`, `BillingPeriodStart`/`End`, `ChargeCategory` `Usage`,
  `ServiceCategory` `AI and Machine Learning`, `ServiceName` `agentgateway`, `ResourceName` = the
  model the caller named, `ConsumedQuantity` = tokens, `ConsumedUnit` `Tokens`,
  `SkuPriceDetails` JSON with `TokenDirection`, `TokenCacheAction` and `ModelId` (the real
  model), `Tags` JSON with `cost_center`, `caller_kind`, `caller`, `client`. Every mandatory
  column of FOCUS 1.4 and of "FOCUS for AI"
  (<https://focus.finops.org/technology-categories/focus-for-ai/>) is filled.
- Export `GET /api/v1/focus?from=YYYY-MM-DD&to=YYYY-MM-DD&format=csv|parquet[&caller_kind=…][&cost_center=…]`,
  streamed, range limited (default at most 92 days), admin only (session, or a bearer JWT with
  the admin claim). The output is validated with `focus_validator` in a test task where it
  supports 1.4, else 1.3, with the gap noted.

## API

JSON under `/api/v1`, admin only. CSRF protection: a `SameSite=Lax` cookie, an `Origin` check and
a custom header on writes.

| Method and path | Request | Response |
|---|---|---|
| `GET /me` | | `{name, admin}` |
| `GET /keys` | | list: `name`, `status` (`active`, `budget_used`, `rotating`, `expiring`, `expired`, `foreign`), `cost_center`, `models`, `monthly_budget`, `requests_per_minute`, `tokens_per_minute`, `expires`, `generations` `[{generation, expires, secret}]`, `spend_month`, `used_percent`, `last_call`, `managed` (bool), `purpose` |
| `POST /keys` | `{name, purpose, cost_center, models, monthly_budget (decimal string), expires (date), requests_per_minute?, tokens_per_minute?}` | 201 `{key: {…}, secret: "vk-…"}` |
| `GET /keys/{name}` | | key + month usage `{spend, calls, tokens_in, tokens_out, cache_read, cache_write, by_model[], last_client}` + `revisions[]` |
| `PATCH /keys/{name}` | `{purpose?, models?, monthly_budget?, expires?, cost_center?, limits?, reason}` with `If-Match` = `resourceVersion` | 200, or 409 |
| `POST /keys/{name}/rotate` | `{overlap_days, reason}` | `{key, secret}` |
| `POST /keys/{name}/revoke` | `{reason, confirm_name}` | 200 |
| `GET /audit?month=&action=&actor=&key=` | | revisions |
| `GET /audit.csv` | | revisions as CSV |
| `GET /models` | | offered models (AgentgatewayModels attached to the configured listener) |
| `GET /gateway` | | policy status, selector, number of key entries, last check |
| `GET /costs/summary?from=&to=` | | totals, by caller kind, unpriced count, journal start |
| `GET /focus` | see above | CSV or Parquet stream |

Money: decimal strings in JSON, `numeric` in SQL. Errors: `{error: {code, message}}`.

## UI

Screens, from the approved HTML mock: key list (attention box, filters, table with budget bars,
gateway status line), empty state with gateway check, new key dialog (with optional requests per
minute and tokens per window fields), one-time key display, key detail (spend, calls, tokens,
details, spend by model, revisions), rotate dialog, revoke dialog (type the name to confirm),
audit log, cost data (FOCUS export, summary, preview, curl example), phone list. Look and tokens
from the platform's portal (its `app.css`):
Inter and Space Grotesk, blue, plus a dark mode.

## Quality bar

The owner's requirement: no vulnerabilities, no races.

- `go test -race ./...`, golangci-lint with gosec, govulncheck, fuzz tests for parsers, envtest
  for all Kubernetes writes including concurrent edits, Postgres tests in a throwaway container,
  authorization tests per route (admin, non-admin, anonymous), CSRF tests.
- Frontend: svelte-check, vitest, Playwright against a stand-in with fixtures.
- Image: multi-stage, static, distroless nonroot, read-only root file system; SBOM, SLSA
  provenance and cosign keyless signing on release tags; the Helm chart as a signed OCI artefact.
- Dependabot (gomod, npm, github-actions, docker) and a weekly mise upgrade workflow; actions
  pinned by SHA; OpenSSF Scorecard; `SECURITY.md`.
- An independent security review before v1.

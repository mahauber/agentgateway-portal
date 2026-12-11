# agentgateway-portal

A portal for agentgateway (>= 1.8.0) in Kubernetes mode: admins manage virtual keys, and every
priced model call from the gateway's OTLP access log is recorded in Postgres and exported as
FOCUS 1.4. One Go binary with an embedded Svelte 5 frontend.

- Tool versions are pinned in `mise.toml` and `mise.lock`. Run tools through mise from inside the
  repository (`mise exec -- <tool> …`); outside of it another version may be picked up. Add a tool
  with `mise use --pin <tool>@<version>` and run `mise lock` afterwards.
- The approved design is [docs/design.md](docs/design.md): storage formats, API, screens and
  quality bar. A change to it needs the owner's word; report a conflict instead of deciding.
- Architecture decisions live in [docs/decisions/](docs/decisions/). Read the ADRs before changing
  the area they cover.

## Layout

| Folder | Content |
|---|---|
| `cmd/agentgateway-portal/` | `main.go`: reads the config, wires the packages and serves; `dist/` holds the built frontend, embedded with `//go:embed all:dist` |
| `internal/` | the packages of the binary, one per component of the design; `identity` (the signed-in actor), `money` (euro as units of €0.00001) and `usage` (what the journal reports per caller) are shared by the others |
| `internal/journal/` | the journal, ported from `sovereign-agentic-platform` (`apps/portal/internal/journal`): OTLP/HTTP intake `Ingest` for `/v1/logs`, the mapping of access log attributes (`DefaultMapping`), `Store` with the write statement, partitions, retention, migrations in `migrations/` and `usage.Source` (`Totals`, `Detail`), and the counters `Metrics` |
| `internal/focus/` | FOCUS 1.4: the view `focus_v1_4` over `journal_daily` (migration 004 in `migrations/`), and the `Exporter` that streams a range of it as CSV or Parquet; `testdata/` holds the golden view rows and CSV |
| `internal/costsapi/` | the admin-only routes `GET /api/v1/focus` and `GET /api/v1/costs/summary`; `New(journal, exporter, metrics, log).Register(mux)` |
| `hack/` | scripts behind mise tasks: `test-db.sh` runs a command against a throwaway Postgres container, `test-focus.sh` writes a sample FOCUS export and `focus-validate.ts` validates it |
| `frontend/` | Svelte 5 + Vite + TypeScript; `npm run build` writes into `cmd/agentgateway-portal/dist` |
| `docs/` | `design.md` and the ADRs in `decisions/` |
| `.github/` | Dependabot, CI (`ci.yml`, checks only) and the weekly mise upgrade |

## Rules

- No comments that explain what code does, why a value was chosen, or background. Doc comments
  on exported identifiers are fine. No comments in `mise.toml`.
- Build what was asked: no features, options or error handling for cases nobody asked for.
- Go: follow the `golang-*` skills of the owner's `homelab-notes-app` repository
  (`.claude/skills/golang-*`); read the matching `SKILL.md` (project-layout, error-handling,
  testing, security, database, concurrency, context, observability, lint, naming) before writing
  code. Dependencies are wired by hand in `main.go`; no DI library.
- Create a package under `internal/` only with real code in it; no placeholder files.
- Scripts live in `hack/`: Bash for small things, TypeScript run with Bun as soon as JSON is
  parsed. No Python.
- Kubernetes objects are the source of truth for keys (ADR-001): no CRD, no second controller.
  Postgres holds the journal and the sessions only.
- A key value is never logged and never stored; only its SHA-256 hash goes into the Secret.
- Money is a decimal string in JSON and `numeric` in SQL, never a float.
- The journal's migrations 001 and 002 stay compatible with the platform's database
  (`sovereign-agentic-platform`, `apps/portal/internal/journal`).
- Hand-picked versions (images, actions, npm packages): pin the newest stable release exactly;
  images by tag and digest, actions by commit SHA with the version as a comment.
- Commits follow Conventional Commits; stage by path.
- `AGENTS.md` is the single file for agent instructions. Never create `CLAUDE.md`.

## Checks

Run before every commit; CI runs the same:

```bash
mise run test
```

It runs the prek hooks: betterleaks, hadolint, actionlint (with shellcheck), biome for the
frontend's TypeScript and JSON, `golangci-lint fmt` and `golangci-lint run`, `go mod tidy -diff`,
`go test -race ./...`, `govulncheck ./...`, and `svelte-check` and `vitest` for `frontend/`. The
frontend hooks run `npm ci` when `node_modules` is older than `package-lock.json`.

`mise run test:db` is not part of it: it runs the Go tests with the build tag `integration` against a
throwaway Postgres 19 container `agp-db-<pid>` (`hack/test-db.sh`) with a memory limit, bound to
`127.0.0.1` and removed with its volumes at the end; it needs Docker.
A Postgres test without `TEST_DATABASE_URL` skips.

`mise run test:focus` is not part of it either: it writes a sample export (CSV and Parquet) from the
fixture rows of `internal/focus` through such a container and validates both with the FinOps
Foundation's `focus-validator` 2.3.0 against FOCUS 1.4, run through `uvx` (`hack/focus-validate.ts`).
It fails on a failed rule that is not a known failure of that validator version, and on a known
failure that passes. It needs Docker and access to PyPI and GitHub.

## Traps

- `//go:embed all:dist` fails to compile without a file in `cmd/agentgateway-portal/dist`. Keep
  `dist/.gitkeep`; the Vite build empties the folder and writes it again.
- TypeScript is pinned to 6.x: `svelte-check` 4.7.9 accepts `typescript` `^5.0.0 || ^6.0.0` only
  (its `peerDependencies`), although 7.x is the npm `latest`.
- The Dockerfile copies `go.mod` and `go.sum` before the sources so that `go mod download` is cached;
  keep both in that `COPY`.
- actionlint runs shellcheck from the `PATH`. On a machine where mise has a shellcheck shim but no
  version for this folder, actionlint stops with a fatal error; `shellcheck` is pinned in
  `mise.toml` for that reason.
- The journal reads the caller of a virtual key call from the attribute `virtual_key` when
  `caller_kind` is `virtual_key`, people and machines from `jwt.sub`, agents from
  `agent_namespace`. The platform's journal reads every caller but agents from `jwt.sub`, which a
  key call does not carry; there such a call counts as `no_caller` (read in its code, not tried).
- `TestMigrations_platformCompatible` pins the SHA-256 of migrations 001 and 002. Never edit them;
  add a new migration instead.
- Cache tokens come from `gen_ai.usage.cache_read.input_tokens` and
  `gen_ai.usage.cache_creation.input_tokens`, which agentgateway 1.8.0 writes into the access log
  (`crates/agentgateway/src/telemetry/log.rs`). Its `gen_ai.usage.input_tokens` already includes
  both: the log takes `input_tokens` of `LLMContext`, which `from_llm_info` in `cel/types.rs`
  sets from `normalized_input_tokens` (read at tag v1.8.0, not tried). The access log carries only
  the total cost (`agw.ai.usage.cost.total`); the cost per direction is in traces only.
- Migration 004 (`focus_v1_4`) lives in `internal/focus/migrations` but continues the journal's
  numbering under the app `journal` in `schema_migration`. Migrate with
  `journal.Migrate(ctx, pool, focus.Migrations())`; a binary that migrates without it refuses to
  start on a database at version 4 ("newer than the migrations of this binary").
- The view reads currency, billing account and provider name from the settings
  `agentgateway_portal.billing_currency`, `.billing_account_id`, `.billing_account_name` and
  `.provider_name` (defaults EUR and `agentgateway`); the exporter sets them per transaction with
  `set_config(…, true)`. A plain `SELECT` on the view in another session shows the defaults.
- The access log has only the total cost of a call, so the view puts a day's cost on the row of the
  uncached input tokens and 0 on the output, cache read and cache write rows; `ChargeDescription`
  says so. Sums of `BilledCost` equal the journal's; the cost per direction does not exist.
  Uncached input is `input_tokens - cache_read_tokens - cache_write_tokens`, floored at 0.
- Never derive a period from a `date` with `date_trunc` without casting to `timestamp` first: on a
  `date` it returns `timestamptz` in the session's time zone. `TestView_settings` runs the view
  under a session time zone of +14:00.
- The Parquet export stores costs as `DECIMAL(38, 18)`, rounded half away from zero; the CSV
  carries the exact `numeric` text. A cost of 10^20 or more fails the Parquet export. CSV text
  cells that start with `=`, `+`, `-`, `@`, a tab or a carriage return get a leading `'`; decimals
  and times never do.
- `unpriced` in `/api/v1/costs/summary` is the counter of this process since it started
  (`journal.Metrics`), not a stored number: it starts at 0 after every restart, and each replica
  counts only the records it received.
- An export that fails after its first byte ends the response with `panic(http.ErrAbortHandler)`,
  so the client sees a broken download instead of a file that looks complete. An error before
  that answers 503 as JSON.
- `focus-validator` 2.3.0 reads `focus_validator/rules/currency_codes.csv` relative to the working
  folder; `hack/focus-validate.ts` runs it in a temporary folder with that file from the
  validator's tag. Its known failures, all from the validator's own 1.4 model and none from the
  data (checked by hand on 2026-12-11): `CAU-CostAndUsage-D-021-M` and `-D-038-M` ask for
  `PublisherName` and `ProviderName`, which FOCUS 1.4 no longer has (its `dataset.md` lists
  `HostProviderName` and `ServiceProviderName`); `CAU-AllocatedMethodDetailsObject-O-000-M`,
  `-O-025-M`, `CAU-CommitmentProgramEligibilityDetailsObject-O-001-M` and
  `CAU-ContractAppliedObject-O-067-M` check the JSON schema of conditional columns the export does
  not have; `CAU-ConsumedQuantity-C-006-C` queries `CommitmentDiscountStatus`, which the export does
  not have, and `-C-005-C`, `-C-003-C` and `-C-000-C` fail as its parents (the console shows
  `-C-009-C` passing). Update `KNOWN_FAILURES` with a new validator version.
- The validator's JUnit report writes `<error>` without a name and some `<testcase>` elements
  self-closed; read it per `<testcase` chunk, not with one regular expression across elements.
- `TokenDirection`, `TokenCacheAction` and `ModelId` in `SkuPriceDetails` are FOCUS-defined only
  from FOCUS 1.5; FOCUS 1.4 asks for an `x_` prefix on keys it does not define. The design names
  them without the prefix, and the validator does not check the keys.

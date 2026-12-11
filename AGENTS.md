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

## Traps

- `//go:embed all:dist` fails to compile without a file in `cmd/agentgateway-portal/dist`. Keep
  `dist/.gitkeep`; the Vite build empties the folder and writes it again.
- TypeScript is pinned to 6.x: `svelte-check` 4.7.9 accepts `typescript` `^5.0.0 || ^6.0.0` only
  (its `peerDependencies`), although 7.x is the npm `latest`.
- The Dockerfile copies `go.mod` alone, because the module has no dependencies yet. Add `go.sum`
  to that `COPY` with the first dependency.
- actionlint runs shellcheck from the `PATH`. On a machine where mise has a shellcheck shim but no
  version for this folder, actionlint stops with a fatal error; `shellcheck` is pinned in
  `mise.toml` for that reason.

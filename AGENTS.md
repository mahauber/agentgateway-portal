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
| `internal/keys/` | virtual keys as labelled Secrets `vk-<name>-<generation>` and their revision ConfigMaps `vk-<name>.v<N>` (ADR-001): validation, create, edit, rotate, revoke, status, and the leader-elected `Cleaner` that marks expiry, removes long-expired generations and trims revisions |
| `internal/gateway/` | reads the AgentgatewayPolicy status and the AgentgatewayModels on the configured listener (unstructured, no generated types); `testdata/crds/` holds the agentgateway 1.8.0 CRDs for envtest |
| `internal/keysapi/` | `net/http` handlers of `/api/v1/keys…`, `/audit`, `/audit.csv`, `/models` and `/gateway`; `Register(mux, Deps)` |
| `internal/kubetest/` | starts envtest for the tests of the packages above |
| `frontend/` | Svelte 5 + Vite + TypeScript; `npm run build` writes into `cmd/agentgateway-portal/dist`. `src/lib/api.ts` is the client of every `/api/v1` route with the types of `src/lib/types.ts`, `src/lib/router.svelte.ts` routes `/`, `/keys/:name`, `/audit` and `/costs` with the History API, `src/pages/` holds one component per screen, `src/components/` the dialogs and parts; `e2e/` the Playwright tests, with the API answered by `e2e/fixtures/api.ts` from the data in `e2e/fixtures/data.ts`; `scripts/shoot.ts` takes the screenshots named like the mock's |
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

The `go test` hook first runs `setup-envtest use -p path 1.37.0`, which downloads the envtest
binaries (etcd, kube-apiserver) into the user cache once, and passes them as `KUBEBUILDER_ASSETS`.
A plain `go test ./...` without that variable skips every test that needs an API server and says
so; set it with `KUBEBUILDER_ASSETS=$(mise exec -- setup-envtest use -p path 1.37.0)`.

`mise run test:e2e` is not part of `mise run test`: it installs Playwright's Chromium headless shell
when it is missing, builds the frontend and runs the Playwright tests in `frontend/e2e` against
`vite preview`, which sends the Content Security Policy the portal serves. Every `/api/v1` call is
answered by route interception from the fixtures; no backend, no cluster. Run it after every change
under `frontend/`. `mise run frontend:shots -- <folder> d-keys d-keys:dark m-keys …` takes the
screenshots of the real UI under the names of the approved mock (desktop 1440x900 at 1.5, phone
412x892 at 2) with the same fixtures.

## Traps

- `//go:embed all:dist` fails to compile without a file in `cmd/agentgateway-portal/dist`. Keep
  `dist/.gitkeep`; the Vite build empties the folder and writes it again.
- TypeScript is pinned to 6.x: `svelte-check` 4.7.9 accepts `typescript` `^5.0.0 || ^6.0.0` only
  (its `peerDependencies`), although 7.x is the npm `latest`.
- `frontend/src/lib/types.ts` and the fixtures are the frontend's reading of the API in
  `docs/design.md`. Where the design leaves a shape open (the key list's `namespace` and `limits`,
  the detail's `key`/`usage`/`revisions`, the revision's `change` and `message`, the `ETag` of a
  key, `/gateway`, `/models`, `/costs/summary`), the backend's shape holds: change the types and
  `e2e/fixtures` to match it, then run `mise run test:e2e`.
- The UI must work under `default-src 'self'` without `'unsafe-inline'`: no `style=` attribute and
  no `style:` directive. Bars are SVG `rect`s with a width in percent. A violation shows as a
  console error, which fails every Playwright test.
- The key value lives only in the state of the dialog that shows it and is dropped on Done or
  close; never put it into storage, the URL or a log. The tests check that it is gone from the DOM
  and from local and session storage.
- betterleaks blocks a commit with a quoted literal that looks like a key next to a word such as
  `secret`. The fixture keys in `e2e/fixtures/data.ts` are joined from pieces for that reason.
- A commit runs the frontend hooks with the unstaged changes stashed. When `package.json` and
  `package-lock.json` are changed but not staged, their `npm ci` installs the committed lockfile;
  run `npm ci` in `frontend/` again afterwards.
- actionlint runs shellcheck from the `PATH`. On a machine where mise has a shellcheck shim but no
  version for this folder, actionlint stops with a fatal error; `shellcheck` is pinned in
  `mise.toml` for that reason.
- prek stashes unstaged changes to tracked files before the hooks run, but leaves untracked files
  in place, and the Go hooks build the whole module. A commit of part of the work fails when an
  untracked package needs the unstaged part; commit in dependency order or keep such a package
  out of the tree until its turn.
- A key name is taken while a revision with result `done` exists, never by a refused or failed
  create alone, so a refused create does not reserve the name. The cleanup loop therefore keeps
  the newest revision and the newest `done` revision of each name when it trims; dropping the
  second would free a revoked name.
- A rotation creates the new generation first and then looks for a pending or done `revoked`
  revision; a revoke writes that revision before it deletes. Both read through the uncached
  reader given to `keys.New`; with a cached reader a rotation during a revoke can leave a live
  generation behind.
- The service writes `expires` as given and the gateway compares `request.startTime <
  timestamp(apiKey.expires)`: a key whose expiry date is `2027-03-01` stops working at
  `2027-03-01T00:00:00Z`, not at the end of that day.

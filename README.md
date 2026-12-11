# agentgateway-portal

Virtual key management and FOCUS cost data for [agentgateway](https://agentgateway.dev) in
Kubernetes mode: admins issue, rotate and revoke consumer keys, and every priced model call from
the gateway's access log is recorded and exported as FOCUS 1.4.

The design is in [docs/design.md](docs/design.md). The repository holds the skeleton so far: the
binary serves `/healthz` and the frontend's shell.

## Prerequisites

[mise](https://mise.jdx.dev); it installs every tool in the versions of `mise.lock`. Docker for
building the image.

## Layout

| Folder | Content |
|---|---|
| `cmd/agentgateway-portal/` | the binary, with the built frontend embedded from `dist/` |
| `internal/` | the binary's packages |
| `frontend/` | Svelte 5 frontend |
| `docs/` | design and architecture decisions |

## Getting started

```bash
mise trust && mise bootstrap
mise run test
```

`mise bootstrap` installs the tools and the git hooks (`prek install`).

## Tasks

`mise tasks` lists them; the ones that matter:

| Task | Does |
|---|---|
| `mise run test` | every check CI runs |
| `mise run build` | builds the frontend and `bin/agentgateway-portal` |

The binary reads `LISTEN_ADDR` (default `:8080`) and `LOG_FORMAT` (`json` or `text`, default
`json`).

## Decisions

Architecture decisions are in [docs/decisions/](docs/decisions/).

## Licence

Apache-2.0, see [LICENSE](LICENSE). Report vulnerabilities as described in
[SECURITY.md](SECURITY.md).

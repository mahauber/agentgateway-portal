# ADR-024: Read-only roles beside admin

## Status

Accepted

Amends [ADR-001](ADR-001-keys-as-labelled-secrets-without-a-crd.md), whose threat model knew
admins and everyone else only.

## Date

2026-12-22

## Context

RFC [#221](https://github.com/mahauber/agentgateway-portal/issues/221), for issue
[#93](https://github.com/mahauber/agentgateway-portal/issues/93): a person was an admin or saw only
My usage. A controller who needs the FOCUS export, a job that fetches it, an internal auditor and a
support colleague who looks at keys therefore all had to be admins, and every one of them is a
sign-in that can issue keys. The owner accepted the RFC on 2026-12-22 with the roles admin, reader
and cost reader and without a role of its own for auditors.

## Decision

- **Two roles that only read.** A `reader` reads everything an admin reads. A `cost_reader` reads the
  cost summary, the FOCUS export and its preview, the budgets and the names of the gateways. Every
  signed-in person keeps My usage and the upkeep of the keys they own
  ([ADR-015](ADR-015-owners-keep-their-keys-on-mine.md)), whatever their roles. Only admins write.
- **One claim value per role.** `oidc.roles.reader` and `oidc.roles.costReader` take a `value` and a
  `claim`, a dotted path that defaults to `oidc.adminClaim`. The value matches as the admin's does:
  exactly, against a string or an entry of a list. Without a value nobody holds the role; an empty
  value matches nothing, an empty string in the claim included. The portal refuses to start with a
  claim that is no dotted path or a claim without a value. A person holds every role that matches,
  and one value may give several roles or a role and admin.
- **One table decides.** The table of `internal/server/access.go` names the roles that may read a
  route, before its handler runs. A route it does not name is for admins only, and the handlers that
  write check for an admin themselves, so no entry of the table can make a role write.
- **Roles are read at sign-in** and kept with the session in the column `roles` (session migration
  006); the column `admin` stays. A tool's bearer token goes through the same function and stays
  limited to `GET` and `HEAD`. Of a session's roles only those count that the portal knows and that
  are still configured.
- **`GET /me` answers `roles`**, `admin` among them, and the log line "signed in" names them.
- **A key's revision says as what the person acted**: `actor_role` is `admin` or `owner`, by the route
  that took the action and not by the roles the person holds. Reader and cost reader never appear
  there, because they change nothing.

What each role reads:

| Route under `/api/v1` | reader | cost reader |
|---|:-:|:-:|
| `GET /gateways`, `/costs/summary`, `/focus`, `/focus/preview`, `/budgets` | yes | yes |
| `GET /keys`, `/keys/{name}`, `/models`, `/gateway`, `/calls`, `/usage`, `/usage.csv`, `/budget-requests`, `/audit`, `/audit.csv`, `/alerts` | yes | no |
| every write outside `/me` | no | no |

### Actors

These join the actors of ADR-001's threat model.

| Actor | Can | Mitigations | Accepted risk |
|---|---|---|---|
| Reader (value of `oidc.roles.reader` in the claims) | Read keys with their owners' names and e-mail addresses, single calls, spend per person by name, budgets and requests, the audit log, alerts and costs | No route of the role writes, tested per route and caller by session and by bearer token; the writes check for an admin once more; no route of the role answers a key value | Personal data reaches more people than the admins; the organisation decides who gets the role |
| Cost reader (value of `oidc.roles.costReader`) | Read cost sums, the FOCUS export and budgets | As above; key list, calls, usage by name and audit log answer 403 | The export names people by the id of `people.idClaim`, key names, cost centres and key metadata; `GET /budgets` also carries the names of alert channels, errors with addresses of the rate limit service and names of Kubernetes objects, and an amount for a single person that someone wrote into `budgets.defaults`, which is refused but listed; exports of a cost reader take the same `FOCUS_MAX_CONCURRENT_EXPORTS` slots and database connections as an admin's |
| Whoever holds a tool's bearer token with a role | What the role reads, until the token expires | `GET` and `HEAD` only, the audience `oidc.bearerAudience`, never the portal's own client | The portal cannot revoke a token before it expires |

## Rationale

The rights are a table of routes and roles because a person who reviews them can read them in one
place, and because forgetting an entry closes a route instead of opening it. The roles come from the
provider, where the organisation already decides who is an admin, and need no store of assignments in
the portal. Keeping the roles in the session, as the admin flag is, avoids giving the stored ID token
a second purpose.

## Alternatives considered

- **A role for auditors** who read the audit log alone: left out by the owner; a reader covers it, at
  the price that an auditor also sees keys, calls and spend per person. It can be added later.
- **Roles defined in the values** as lists of routes: route names would become configuration, and
  every new route a question to every operator.
- **A list of values per role**: admin takes one value today, and providers can put several groups
  into one role. It can be added later without breaking anything.
- **A cost reader sees Usage without people**: the rule would hang on query parameters instead of the
  route, and one missed parameter would show names.
- **Working out the roles on every request** from the ID token kept in the session: saves the
  migration, but gives a token kept for sign-out only a second purpose.

## Consequences

- The chart values `oidc.roles`, the variables `OIDC_READER_VALUE`, `OIDC_READER_CLAIM`,
  `OIDC_COST_READER_VALUE` and `OIDC_COST_READER_CLAIM`, the field `roles` of `GET /me`, the role
  names and session migration 006 are contracts of [compatibility.md](../compatibility.md). All are
  additive: an installation that configures no role answers as before.
- A role given at the provider counts from the person's next sign-in. One taken away counts until the
  session ends, at most `sessionMaxAge`; removing the role's `value` from the portal's configuration
  ends it for open sessions as well. The session keeps the role, not the value that gave it, as it does
  for admin: a changed `value` or `claim` counts for new sign-ins only.
- Every new route that reads needs a decision per role; until then it is for admins only.
- Reading leaves no trace of who read what.
- The UI derives the pages and actions it shows from `roles` of `GET /me`; the server refuses
  regardless. A cost reader gets no key list, so Cost data offers them neither cost centres to choose
  from nor filters by key metadata; the API still accepts both.

## Migration

Nothing to do at the upgrade. During a rolling upgrade a pod of the earlier release ignores the
column and answers a role 403, and a session it creates has no roles until the person signs in again.
A binary refuses a newer session schema, so a downgrade needs the database from before the upgrade,
also where no role is configured.

# ADR-023: One claim names a person at the gateway and the portal

## Status

Accepted

Amends [ADR-014](ADR-014-mine-a-read-only-page-for-every-signed-in-person.md), whose My usage
found a person's calls by the subject of the portal's sign-in, and
[ADR-004](ADR-004-journal-from-the-otlp-access-log.md), whose journal recorded people and
applications by `jwt.sub` alone.

## Date

2026-12-21

## Context

Issue [#200](https://github.com/mahauber/agentgateway-portal/issues/200): with Entra ID, My usage
stays empty when the gateway and the portal use app registrations of their own. The journal
records a person's call under the `jwt.sub` of the token the gateway checked, and My usage reads
the calls under the `sub` of the portal's ID token. Entra ID issues `sub` per application (a
pairwise subject), so one person has two subjects and sees an empty month. The `oid` claim names
the person the same in every application of the tenant, and the access tokens of applications
carry the `oid` of their service principal. Budgets per person have the same gap: the person
entry of a budget policy counts under the value its expression reads, and the portal asks the rate
limit service with the person's id.

The owner approved the design on 2026-12-21 (the comment "Design approved by the owner" on #200),
and chose one setting for the gateway's access log and the portal's sign-in.

## Decision

- **One setting**: the chart value `people.idClaim` (default `sub`, a dotted path as
  `gatewayPolicy.accessLog.callerNameClaim`) sets `OIDC_PERSON_CLAIM` for the portal and, when it
  is not `sub`, adds the access log attribute `portal.person` with that claim (`jwt["oid"]`) to the
  chart's access log policy. A gateway with an access log policy of its own, such as one in another
  cluster, adds the same attribute; the docs say so.
- **The journal** reads the caller of the kinds `person` and `machine` from `portal.person` first
  and from `jwt.sub` when the record has no text there. Without the attribute nothing changes; a
  token without the claim makes the expression fail, agentgateway leaves the attribute out, and the
  call is recorded under `jwt.sub` instead of being dropped.
- **The portal** reads the claim from the ID token at sign-in (from a bearer token's claims for a
  tool) and stores it with the session as `person_id` (session migration 005). The actor carries
  it as `Person`. My usage, the person's own budgets and the check that a budget request names the
  person's own budget use it instead of `sub`. A token without the claim still signs in; the log
  names the claim, and My usage answers `person_id_missing` instead of an empty month. While the
  claim is `sub`, sessions store no person id and stand for their subject, as those from before
  migration 005 do, so a later change to another claim shows the notice instead of an empty month.
- **Kept on the subject**: the binding of person owners to a sign-in (ADR-019), the audit's
  `actor_subject`, the requester of a budget request and the sessions keep `sub` and the issuer.
- **Budgets per person**: the budget policy's person entry must read the same claim,
  `default(jwt.oid, jwt.sub)` with Entra ID, whose default is the journal's. The docs say so, and the page Budgets warns when a person entry's expression does
  not read the claim of `people.idClaim`. The check compares text (`jwt.<claim>`,
  `jwt["<claim>"]`, `jwt['<claim>']`) and parses no CEL.
- **Existing data** stays as recorded: rows from before the change carry no `oid` and remain under
  the old subject. My usage shows a person's calls from the change on, and Usage lists the person
  under the old id for the time before it.

## Rationale

The id must be the same at the gateway and at the portal, and only the operator knows which claim
their provider keeps stable across applications. One value for both ends keeps them from drifting.
Recording the claim's value as the caller, rather than mapping subjects afterwards, needs no table
of subjects per person and no call to the provider, and the journal, the FOCUS export and the
dashboards keep one caller per person. Reading the claim at sign-in, as the groups and the admin
claim are, keeps the routes of My usage taking the person from the session alone.

## Alternatives considered

- **Map the gateway's subject to the portal's** in a table filled at sign-in: needs both subjects
  of a person at once, which neither token carries, and a lookup per call.
- **Two settings**, one for the access log and one for the sign-in: the owner chose one value, so
  that they cannot disagree.
- **Rewrite the journal's past rows**: they carry no `oid`, so there is nothing to map them by.
- **Refuse a sign-in without the claim**: would lock a person out of their keys over a page that
  only reads usage; the notice on My usage and the log say what is wrong instead.

## Consequences

- The chart value `people.idClaim`, the environment variable `OIDC_PERSON_CLAIM`, the access log
  attribute `portal.person`, the field `person_id_missing` of `GET /api/v1/me/usage` and session
  migration 005 are contracts of [compatibility.md](../compatibility.md). All are additive: with
  the default `sub` nothing changes.
- A change of the claim splits a person's history: the months before it stay under the old id. The
  journal does not merge them.
- A budget policy whose person entry reads another claim than `people.idClaim` still counts at the
  gateway, but neither My usage nor a request for more finds the budget; the page Budgets warns.
- The page Usage lists people under the recorded id; for keys owned by a person, its keys tab
  still matches owners of the kind `subject` by the portal's subject, which differs from an `oid`.
- A downgrade to a release without migration 005 needs the database from before the upgrade, as
  for every migration.

## Migration

Additive. With the default `sub` the chart adds no attribute, the journal records `jwt.sub`, and
sessions store no person id. Setting `people.idClaim: oid` takes effect for calls after
the gateway has the new access log policy and for sign-ins after the portal restarted with it;
people signed in before see the notice on My usage until they sign in again. A change from one
claim other than `sub` to another shows them no notice: their sessions keep the old id until they
end. Change the budget policy's person entry to the same claim at the same time, at the start of a
month and with no open requests for budgets per person: the counters belong to the old value, so
everyone starts again at zero, and a grant of an older request credits a counter no call uses.

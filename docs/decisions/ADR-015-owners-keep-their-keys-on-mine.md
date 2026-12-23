# ADR-015: Owners keep their keys on Mine

## Status

Accepted

Note of 2026-12-16 (issue [#169](https://github.com/mahauber/agentgateway-portal/issues/169)): the
page Mine is now called My usage, at `/my-usage`; the owner routes stay under `/api/v1/me/keys`.
The decision below is unchanged.

Amended on 2026-12-22 by RFC [#221](https://github.com/mahauber/agentgateway-portal/issues/221)
(issue [#228](https://github.com/mahauber/agentgateway-portal/issues/228),
[ADR-024](ADR-024-read-only-roles-beside-admin.md)): a revision now says in `actor_role` whether the
person acted as `admin` or as `owner`, by the route that took the action, so an admin acting on My
usage is recorded as owner. The consequence below that a revision does not say so holds only for
revisions from before.

Amended by [ADR-026](ADR-026-export-and-erasure-of-a-person.md) on 2026-12-23: the audit log names the
owner as actor until its retention ends, or until an erasure puts `erased` in their place.

## Date

2026-12-16

## Context

Until now only admins wrote keys. ADR-014 made Mine a read-only page on which every signed-in
person sees the keys they own, by the one matching of `identity.Contact.Includes`. A key's owner
who needed a new value after a leak, wanted to end a rotation's overlap, or wanted the key's
alerts in another channel had to ask an admin.

Issue [#96](https://github.com/mahauber/agentgateway-portal/issues/96) first proposed self-service
keys. The owner changed its scope on 2026-12-16: people who call models themselves use their own
token, virtual keys are for machines and teams and an admin creates them on request, and owners do
the upkeep of their keys without a ticket. More budget comes through the requests of
[#157](https://github.com/mahauber/agentgateway-portal/issues/157).

## Decision

- **Owners rotate, revoke the previous key, revoke and choose the alert channel** of the keys they
  own, on the page Mine. The owner is who `identity.Contact.Includes` says: the person named as
  owner by e-mail address or subject, every member of the owning group by the groups claim, and
  for a key from before owners its creator, as Mine shows it.
- **Nothing else.** Budget, budget mode, models, limits, expiry, cost centre, purpose, metadata,
  the owner and the rotation interval stay with admins; so do the alert thresholds, which an
  owner's change of channel keeps. Owners create no keys.
- **Routes of their own under `/api/v1/me/keys/{name}`**, with the query parameter `gateway` as on
  the admin routes: `POST …/rotate`, `POST …/revoke-previous`, `POST …/revoke` and `PATCH …` with
  the alert channel only. The admin routes stay admin-only.
- **The key service checks ownership**, on the key as it reads it for the action (`AsOwner` on the
  action's input), after the same reads and before the same writes as an admin's action. A key the
  person does not own answers 404, as a key that does not exist, before any other check; an
  expired key takes no owner action (409). Everything else is the admin path: the revision with the
  acting person as actor, refusals, `resource_version` conflicts, the gateway's behaviour and the
  alerts.

## Rationale

- The upkeep of a key is the owner's business, and a leaked value should not wait for an admin.
- Checking in the service, on the generations the action then writes, binds the check to the state
  it acts on: a rotation updates the generation it checked with that generation's
  `resourceVersion`, an edit and a revocation of the previous key compare the `If-Match` with it,
  so an owner change in between ends in a conflict, not in a write by someone who no longer owns the
  key.
- Answering 404 for a key of someone else tells a person nothing about the keys of others.
- Separate routes keep the admin routes as they are and let the route test list exactly what a
  person who is not an admin reaches.

## Alternatives considered

- **Opening the admin routes to owners with a check per route.** Rejected: every field of an edit
  would need its own rule, and one missing rule would let an owner raise their budget.
- **Checking ownership in the handler on the key list.** Rejected: the list may be older than the
  write, and the issue asks for the state at the moment of the action.
- **Self-service creation**, the issue's first scope. Dropped by the owner on 2026-12-16.

## Consequences

- People who are not admins now write key objects. ADR-009 still holds: the portal writes key
  Secrets and revision ConfigMaps only, and an owner's action writes the same objects an admin's
  does.
- The audit log names the owner as actor; a revision does not say whether the actor acted as owner
  or as admin.
- An admin acting on Mine is an owner like anyone else there: only on keys they own.
- The group comes from the session, so a person removed from a group keeps the group's keys until
  the session ends ([ADR-014](ADR-014-mine-a-read-only-page-for-every-signed-in-person.md)).
- The routes, their fields and the larger set of routes open to people who are not admins are
  contracts of [compatibility.md](../compatibility.md#http-api).

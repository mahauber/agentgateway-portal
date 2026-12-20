# ADR-019: Bind person owners to their sign-in

## Status

Accepted

Amends [ADR-014](ADR-014-mine-a-read-only-page-for-every-signed-in-person.md) and
[ADR-015](ADR-015-owners-keep-their-keys-on-mine.md) on how an owner of the kind `person` matches
a signed-in person.

## Date

2026-12-20

## Context

`identity.Contact.Includes` matched a person owner by comparing the owner's e-mail address with
the verified e-mail address of the sign-in (#185). An e-mail address is not a stable identifier
of a person: providers let it change, and an organisation may give an address that was used
before to someone else. Whoever held the address at sign-in counted as the owner, with the owner
actions of ADR-015. The subject and issuer of a sign-in are never reassigned (OpenID Connect
Core; Microsoft's identity platform documentation recommends `sub` or `oid` over e-mail for this
reason).

RFC [#192](https://github.com/mahauber/agentgateway-portal/issues/192) proposed binding person
owners to the subject and issuer of the portal's own sign-in. The owner accepted it on
2026-12-20.

## Decision

- **A person owner gains optional `subject`, `issuer` and `bound_at`** in the owner annotation.
  A bound owner matches by subject and issuer only; an owner not yet bound by verified e-mail
  address as before. The e-mail address stays the contact. Group and subject owners are
  unchanged.
- **The leader binds** in the cleanup loop of each gateway (`keys.Cleaner`), which passes over
  every key once a minute: it reads the sessions that have not ended (`auth_session`: subject and
  the e-mail address the portal counts) with the configured issuer, and for each unbound person
  owner whose address belongs to exactly one subject among them writes the binding to every
  generation through the key service, with the `resourceVersion` it read and a revision
  `owner_bound` (actor `portal`, with the name of the session it bound from). Sign-in itself
  writes nothing.
- **Two or more subjects with the address at once bind nothing.** The loop writes one revision
  `owner_ambiguous` per set of subjects; the key list's attention box and the key page show the
  key as "owner ambiguous" until an admin edits its owner, and the loop does not bind it before.
- **No write accepts the binding**: create and edit refuse `subject` and `issuer` on a person
  owner and `bound_at` on any, so no admin can enter a subject for a person. An edit that keeps
  the owner's address keeps the binding; one that changes it drops it.
- **Admins unbind** with `POST /api/v1/keys/{name}/owner/unbind` (`If-Match`, a reason, revision
  `owner_unbound`), for example after a provider migration changed the subjects.
- **Only the portal's sign-in is a source**, never the subjects the journal records from the
  gateway's tokens: Microsoft Entra ID issues a pairwise `sub` per application.

## Rationale

- Subject and issuer identify a person for good; once bound, a reassigned address no longer
  carries the key.
- The cleanup loop already reads every key of every gateway once a minute on one replica, so the
  binding costs one read of the sessions per pass while unbound person owners exist, and it sees
  all sessions at once, which is what reveals two people with one address.
- Until a key is bound the address matches as before, so the delay of up to a minute changes
  nothing for the person.
- Holding back the binding of an ambiguous owner until an admin has looked keeps the loop from
  picking whoever happens to stay signed in.

## Alternatives considered

- **Keep matching by verified e-mail address** (the state after #185). Rejected: the address can
  move to another person.
- **Bind right after sign-in on the replica that handled it.** Immediate, but a read of every key
  of every gateway per sign-in, and no view of two sessions that share an address.
- **Bind only when an admin creates or edits a key.** Many keys would stay unbound for long.
- **Owners as roles of the identity provider instead of persons.** Considered and set aside by the
  owner for now.

## Consequences

- A person whose subject changes at the provider loses access to their keys on My usage until an
  admin unbinds them.
- The leader reads the sessions table once a minute per gateway while a key has an unbound person
  owner; the key list reads the revisions on each load while such a key exists, to show
  ambiguous owners.
- A binding is a write to the key Secrets and a revision, as every other write of the loop, and
  runs to its end under `context.WithoutCancel`; a key changed between the read and the write is
  left for the next pass.
- The owner annotation, the `owner` object of `/api/v1/keys` and `/api/v1/me/keys`, the route
  `POST /keys/{name}/owner/unbind` and the revision actions `owner_bound`, `owner_unbound` and
  `owner_ambiguous` are contracts of [compatibility.md](../compatibility.md), all additive.
  Release 0.3.0 ignores the binding and matches by e-mail address again, and refuses an edit of a
  bound key that leaves the owner alone.

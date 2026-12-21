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
  every key once a minute: it reads the sessions that have not ended (`auth_session`: subject,
  the issuer the session records since session migration 004, the e-mail address the portal
  counts and when the session began) of the configured issuer, and for each unbound person owner
  whose address belongs to exactly one subject among the sessions that began after the owner's
  newest change (an unbinding or an admin's edit of the owner) writes the binding to every
  generation through the key service, with the `resourceVersion` it read and a revision
  `owner_bound` (actor `portal`, with the name of the session it bound from). Sign-in itself
  writes nothing. Sessions without a recorded issuer never bind (review of PR #196).
- **No binding when unverified addresses are trusted.** With `oidc.trustUnverifiedEmail` an
  address may not be verified, so the loop binds nothing and person owners keep matching by
  e-mail address (review of PR #196).
- **Two or more subjects with the address at once bind nothing.** The loop writes
  `ambiguous_since` into the owner annotation of every generation, with a revision
  `owner_ambiguous`, and one more such revision per further set of subjects. The key list's
  attention box and the key page show the key as "owner ambiguous", read from the annotation,
  until an admin edits its owner, which drops `ambiguous_since`; the loop does not bind it before
  (owner decision on PR #196). Until then nobody matches the owner by e-mail address: the key is
  missing from My usage and only admins act on it (owner decision on the review of PR #196).
- **Binding and ambiguity live in the owner annotation**, not in an annotation of their own, and
  the revisions are the audit record only (owner decision on PR #196): before 1.0.0 the downgrade
  break below is acceptable, and reading the annotation spares the key list a read of all
  revisions.
- **No write accepts the binding**: create and edit refuse `subject` and `issuer` on a person
  owner and `bound_at` and `ambiguous_since` on any, so no admin can enter a subject for a person. An edit that keeps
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
  picking whoever happens to stay signed in, and refusing the address meanwhile keeps a second
  holder of it away from the key.
- Counting only sessions that began after the owner's last change keeps an unbinding from being
  undone by a session that was still open, and an owner edit from being bound to a sign-in of
  the former holder.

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
  owner. The key list reads no revisions for ambiguity.
- A binding is a write to the key Secrets and a revision, as every other write of the loop, and
  runs to its end under `context.WithoutCancel`; a key changed between the read and the write is
  left for the next pass.
- The owner annotation, the `owner` object of `/api/v1/keys` and `/api/v1/me/keys`, the route
  `POST /keys/{name}/owner/unbind` and the revision actions `owner_bound`, `owner_unbound` and
  `owner_ambiguous` are contracts of [compatibility.md](../compatibility.md). They are additive
  for clients, but a downgrade breaks: release 0.3.0 ignores the binding and matches by e-mail
  address again; its API refuses an edit of a bound key that leaves the owner alone, and its UI
  sends the owner with every edit, which silently drops the binding.
- Session migration 004 adds the column `issuer` to `auth_session`; sessions from before it have
  none and bind nothing until their person signs in again.

## Migration

Additive for keys. A person owner keeps matching by e-mail address until its person signs in
after the upgrade, which writes a session with an issuer, and the loop binds it. A key without an
owner annotation belongs to its creator by subject and issuer (`WithOwners`); the loop does not
bind it, and an edit or a rotation stores that creator as an owner of the kind `subject`, which
needs no binding. Such a key gets a person owner, and then a binding, only when an edit names one.

# ADR-010: Rotation reminders, not automatic rotation

## Status

Accepted

## Date

2026-12-15

## Context

An admin rotates a key in the portal: the rotation writes a new generation with a new value, shown
once, and leaves the older generations valid for an overlap of `keys.rotationOverlapDays` (default
0, 1, 7 or 14 days). The key keeps its name, so its budget counter and its journal caller carry
over (ADR-001). A key value is never stored; only its SHA-256 hash goes into the Secret (AGENTS.md,
Rules).

Issue [#95](https://github.com/mahauber/agentgateway-portal/issues/95) (2026-12-14) asked for a
maximum lifetime and for rotation on a schedule, compared with LiteLLM, which offers scheduled
rotation in its Enterprise edition. For the schedule it named two ways: the portal rotates when the
interval is due and delivers the new value to the owner through a one-time link or on the key
page, or, "simpler first step", it reminds the owner to rotate.

Pull request #127 (2026-12-15) built the reminder and recorded why: an automatic rotation creates a
value that is shown once and stored nowhere; delivering it later needs a one-time link or similar,
which means storing the value, against the rule above. The owner's follow-ups of the same day are
in [#129](https://github.com/mahauber/agentgateway-portal/issues/129).

## Decision

- **A rotation interval is a reminder.** A key may carry an interval from
  `keys.rotationIntervalDays` (the binary offers 30, 90 and 180 days within `keys.maxLifetime`;
  the chart's default `[]` leaves that to the binary). It is stored in an annotation on every
  generation and copied by a rotation; the gateway does not read it. The rotation falls due at the
  newest generation's `issued` plus the interval, never for an expired key.
- **The portal says so; an admin rotates.** The leader's cleanup loop writes one `rotation_due`
  revision per generation; the key list, the key page and the attention box show the due
  rotation, and the gauge `keys_rotation_due` counts due keys. Sending the reminder to the key's
  owner is left to the alerts of [#91](https://github.com/mahauber/agentgateway-portal/issues/91).
- **An overlap can end early.** "Revoke previous key" sets the expiry of every older generation to
  now, keeps the current one and writes a `previous_revoked` revision
  ([#116](https://github.com/mahauber/agentgateway-portal/issues/116), pull request #117,
  2026-12-14).
- **The interval stays within the lifetime** (#129, pull request #130): an interval longer than
  `keys.maxLifetime` fails the chart's render, the binary's configuration and the API. Keys whose
  expiry lies beyond the lifetime, for example after it was lowered, are listed for attention; keys
  not from the portal among them are listed read-only.
- **Automatic rotation is not built.** It waits for a safe way to deliver the new value,
  [#128](https://github.com/mahauber/agentgateway-portal/issues/128).

## Alternatives considered

### Automatic rotation with a one-time link

- Pros: no admin step when a rotation falls due.
- Cons: the portal would store the new value, encrypted, until it is fetched, against the rule
  that a key value is never stored; the link needs its own threat model (who may open it, its expiry, the
  encryption key), and it is open what happens when the owner never fetches the value (#128).
- Deferred to #128.

### Automatic rotation into a secret store the owner names

- Named in #128 as an alternative delivery, for example Vault or a Kubernetes Secret in the
  owner's namespace, or rotation only for keys whose client reads such a store. Not assessed yet.

### Rotate again to end an overlap

- What a leak of the previous value needed before #116. "Revoke previous key" ends the overlap
  without a new value.

## Consequences

- Nothing rotates by itself: a key whose rotation is due keeps working until its expiry, and an
  admin has to see the reminder in the portal until #91 sends it. Since pull request #144 the
  alert rule `rotation_due` sends it to the key's channel, once per due date
  ([ADR-013](ADR-013-alerts-to-channels-per-key.md)).
- A new value still reaches its user only through the admin who rotated, once.
- "Revoke previous key" relies on the expiry rule of the key policy; without that rule the previous
  value works until the cleanup loop deletes its Secret (ADR-001, Key handling).
- Lowering `keys.maxLifetime` never breaks the chart's render by itself; only an explicitly
  configured longer interval does (pull request #130).
- The annotation, the revision actions `rotation_due` and `previous_revoked` and the new API fields
  are contracts of [compatibility.md](../compatibility.md). A release before them shows the new
  revisions as they are and drops the annotation from a generation it rotates (pull request #127).

# ADR-026: Export and erasure of a person

## Status

Accepted

Amends [ADR-001](ADR-001-keys-as-labelled-secrets-without-a-crd.md): a revision is no longer written once
and only trimmed. The retention and an erasure rewrite the people in it, and an erasure also those in the key
Secrets. Amends [ADR-006](ADR-006-journal-single-calls-and-exact-sums.md): besides the journal's write
statement an erasure changes `journal_daily`, and it deletes single calls before their month ends. Amends
[ADR-015](ADR-015-owners-keep-their-keys-on-mine.md): an owner's name stands in the audit log until its
retention ends or an erasure replaces it. Amends
[ADR-016](ADR-016-budget-amounts-in-configmaps-rendered-for-the-rate-limit-service.md): `budget_audit` is
append-only but for the retention and an erasure.

## Date

2026-12-23

## Context

RFC [#242](https://github.com/mahauber/agentgateway-portal/issues/242), for issue
[#100](https://github.com/mahauber/agentgateway-portal/issues/100): people ask what the portal holds about them
and want to be removed. Their data lies in the journal, the sessions, the budget tables (since #260 also the
budget tiers of the month and what was carried over between them), key Secrets and
revisions of every gateway. The portal had no way to find, hand over or remove it, and kept the budget tables
for good. The sums must stay exact, because costs are charged by them, and the audit log must still answer who
issued a key. The owner accepted the RFC on 2026-12-23. It was built in four steps:
[#243](https://github.com/mahauber/agentgateway-portal/issues/243) the retention,
[#245](https://github.com/mahauber/agentgateway-portal/issues/245) search and export,
[#256](https://github.com/mahauber/agentgateway-portal/issues/256) the erasure and
[#261](https://github.com/mahauber/agentgateway-portal/issues/261) the page Personal data.

## Decision

Of the RFC:

- **Everyone downloads their own data; admins export and erase.** A search only proposes ids, and an admin
  confirms them.
- **An erasure renames, it does not delete.** The daily and monthly sums go to a random id, one per person.
  The leader repeats that every hour for 24 hours, because calls still arrive.
- **The last pass deletes the single calls**, since their times and trace ids lead back to the person, and the ids
  and names the erasure was asked for.
- **The person's own actions stay in the audit log by default**, until `keys.auditRetentionMonths` ends, with
  replacing them as a choice per erasure. The budget tables end with the same setting.
- **Refused while the person owns a working key or has an open budget request.** The portal does not decide
  which application stops.

Made while building:

- **The random id stands in the journal alone.** Everywhere else the word `erased` stands, the same for
  everyone. A kept name in a revision or budget row beside the random id would have told every reader whose sums
  they are. The random id is shown once, after the start, and never in the list; an admin who erases themselves does
  not see it.
- **Doubt changes nothing.** An address that someone else signed in with, or that stands with another owner's
  name, is contested: the export leaves out and the erasure leaves alone what only the address leads to, and
  both say so. The evidence is kept with the ids, because the erasure's own passes remove it. An admin can confirm
  other spellings of the name.
- **Nobody removes their own trail.** Replacing the own actions needs another admin.
- **Ids that match nothing refuse the start**, because an ordinary word would be removed from other people's
  texts. The preview shows each id with its names, warns when different names stand with them, also with a single
  id, and lists the keys that only the address or a confirmed spelling leads to.
- **What readers see of an error is a number per code**, never a text that may name the person's key.

## Rationale

Deleting the sums would change closed months in every report. A random id keeps them and the number of people
right, and FOCUS wants a principal to be one principal. The hourly passes need no state but the ids: what was
renamed no longer matches, so a pass after a crash or a lost Lease goes on where the last one stopped.

A wrong erasure cannot be repaired, a missing one can be repeated. So each open question was decided for the
answer that changes less, and the result says what was left.

## Alternatives considered

- **Delete all rows of the person**: costs and calls of past months change, and the monthly sums no longer
  match what was charged.
- **One shared id for everyone**: hides more, but mixes people in FOCUS and cannot be split again.
- **The random id in the audit log too**, so that the actions of one erased person stay together: links kept names
  to the sums.
- **Replace the person's actions always, as #100 asked**: nobody can say later who issued a key, and an admin
  could erase their own trace.
- **A sealed table of the erased ids**: a second secret to guard, and the erasure is no longer final. A hash
  does not help, since addresses and directory ids can be tried out.
- **Keep the single calls under the random id**: a repeat would still be recognised, but the trace ids lead to
  the person.
- **Open search and export to readers**: possible later without breaking anything, closing it would not be.

## Consequences

- What is left is still one person's history. Someone alone in a cost centre can be recognised.
- A record sent again after the last pass counts twice, and a second erasure does not repair that.
- `PrincipalId` changes in closed months. Files in a bucket need a repair run
  ([ADR-025](ADR-025-focus-export-to-object-storage-with-a-cronjob.md)).
- A restored backup brings the person back. The operator keeps their own list of erasures.
- An erasure stays open, with the ids stored, until every gateway has answered. Two gauges show one that is stuck.
- An erased person who goes on calling keeps their counters at the rate limit service, while the record of what
  was carried over between budget tiers (`budget_carry_over`,
  [ADR-016](ADR-016-budget-amounts-in-configmaps-rendered-for-the-rate-limit-service.md#a-change-of-tier)) names them
  no longer. Further changes of tier in the same month can then carry use over twice. Preventing it would need
  a link from the person to the erased row.
- A new place that can hold a person must join the export and the erasure. Two tests search every table, Secret
  and revision for the marks of a person and fail on one that is missed.
- The trigger of `budget_audit` protects against mistakes, not against someone with the database password; that is
  the same as before.

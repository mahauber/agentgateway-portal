# Personal data

What the portal stores about a person, for how long, and how to answer someone who asks for it or wants to
be removed (RFC [#242](https://github.com/mahauber/agentgateway-portal/issues/242)). Whether that satisfies
a law is for the operator to decide.

- A signed-in person downloads their own data on My usage with **Download my data**.
- On the page **Personal data** an admin [exports the data of anyone](#answer-a-request), after a search for the
  person's ids,
- and [erases a person](#erase-a-person): a random id takes the place of theirs, and the sums stay, with
  [two exceptions](#sums-and-late-records).
- Without either, the [retention](#what-the-portal-holds) ends most data on its own.

[ADR-026](decisions/ADR-026-export-and-erasure-of-a-person.md) records why it works this way.

![The page Personal data: a search for "linden" with two people of the same name, the journal id, sign-in, e-mail address and a second spelling of one of them ticked, the confirmed ids with the buttons Download data and Erase, and the list of erasures with one running, one refused and one done](images/personal-data.webp)

## What the portal holds

A person has two ids. The **journal id** is the value of the claim `people.idClaim` (default `sub`) in the
token the gateway checked. The **sign-in** is the `sub` of the portal's own sign-in with its issuer. They
can differ ([ADR-023](decisions/ADR-023-one-claim-names-a-person-at-the-gateway-and-the-portal.md)). An
e-mail address names a person only as the owner of a key.

| Place | What it holds | How long | Part of the export |
|---|---|---|---|
| Table `journal_event` | journal id, name, cost centre, budget tier, client, time and trace id of each call | the current month and `journal.eventRetentionMonths` before it (default 1) | `calls` |
| Table `journal_daily` | journal id, newest name, cost centre, sums per day | `journal.dailyRetentionMonths` (default 13) | `daily_sums` |
| Table `journal_monthly`, view `usage_monthly` | the same per month | follows the daily sums | `monthly_sums` |
| Table `journal_tier` | journal id and the budget tiers of this month's calls, if the access log names them | the current month | `budget_tiers` |
| Table `auth_session` | subject, name, e-mail address, groups, roles, person id, the ID token | the session, at most `sessionMaxAge` (default 10h); an ended one is deleted at the next sign-in of anyone | `sessions` |
| Key Secrets | the owner (e-mail address, subject, name); the name of who issued or last rotated the key, and why | until the key is removed | `keys` |
| Revision ConfigMaps of keys | who acted, the owner before and after, the sign-ins found for an owner, reason and message | `keys.auditRetentionMonths` (default 13); the last ones of a key name stay, [without people](compatibility.md#revision-configmaps) once the key has no Secret | `key_actions` |
| Table `budget_audit` | who acted, the journal id in the budget's values, the reason | `keys.auditRetentionMonths` | `budget_actions` |
| Tables `budget_request`, `budget_raise` | who asked and who decided, the journal id in the budget's values, reasons | `keys.auditRetentionMonths` | `budget_requests`, `raises` |
| Table `budget_carry_over` | journal id, tier and units of what was [carried over](budgets.md#a-change-of-tier) when the tier changed, and the tiers with use then | `keys.auditRetentionMonths` | `carry_overs` |
| ConfigMaps `budget-amounts-<gateway>`, `budget-defaults-<gateway>` | an amount for one person, if someone wrote one by hand; the portal applies none | until it is removed there | `budget_amounts` |
| Counters of the rate limit service | the journal id in the counter's key | the month | `budget_counters`, this month's use |
| Table `alert` | for a request for more budget: the requester's name and reason in the message | `alerts.retentionMonths` (default 13) | `alerts` |
| Table `person_request` | the admin who exported someone's data or erased someone, when and why, never whose; an erasure holds the person's ids and names until it ends | `keys.auditRetentionMonths`, for an erasure from its end | `person_requests`, those the person made as an admin |
| The portal's log | subject and name at sign-in and at writes | your log system | not in it |

**Outside the portal**, and in no export: the gateway's own access log and the Collector, traces, messages
already sent to channels, downloaded FOCUS and CSV files, Superset's cache, and backups with their WAL
archive.

**Not about a person by design, but often in practice:** key names (`anna-laptop`), key metadata, purposes,
and a cost centre with one person in it. Do not put people's names there.

## What an export shows

One JSON document with `format` 1. `ids` names the ids it covers, `notes` says what is not in it, and
`incomplete` lists objects that could not be read, such as a key Secret whose owner is damaged; it is empty
as a rule. The last member is `"complete": true`: a file without it was cut short.

- **Other people appear by role only**: `by`, `requester` and `who` are `self`, `admin`, `owner`, `other`,
  `group`, `portal`, `outside the portal` or `unknown`. Another person's id in the values of a budget
  shows as `withheld`.
- **Texts someone else wrote are withheld** and marked (`reason_withheld`, `texts_withheld`), but for those the
  person sees on My usage anyway: the purpose of an own key, and the answer to an own request.
- **In the texts that are shown**, e-mail addresses of others and the names and ids of everyone the portal
  knows read `[removed]`. A name the portal does not know, or part of one, stays: read the file before you
  hand it over.
- **Keys of a group are not in it.** They belong to the group, and the group's members see them on My
  usage. What the person did with them is in `key_actions`. A person whose address is the contact of a group's key
  finds that key by name, with `who` `group`.
- **Never in it**: the ID token, hashes of sessions and keys, metadata of keys (`metadata_withheld`), and the
  addresses of alert channels.
- **An owner who is only an e-mail address** counts as the person unless the key's owner is
  [ambiguous](design.md#key-storage) or the address is in doubt. It is in doubt when the portal
  has seen it with a sign-in that is not among the ids: in a session, a binding, a key someone
  created for themselves, an action or a budget request as the key's owner, or an action by someone with the
  name recorded for the owner. It is in doubt too when a key or revision names an owner with the address and a
  name that is none of the person's [names](#names). Keys and past revisions that name only such an address are left
  out, and `notes` says so. A person's own download still shows the keys that My usage shows them, with the
  other name as `[removed]`. Revisions without `actor_role` do not say whether an
  admin or the owner acted, so there every rotation or revocation by someone else counts. An address that was
  given to a new person without any such trace is not noticed: check `key_actions` when addresses are reused.

Amounts are in `currency`; `units` are budget units.

The portal answers with everything or not at all. While a gateway's cluster, the database or the rate limit
service does not answer, the export answers 503 and names the gateway if it is one. If the connection breaks
while the file is sent, the download fails.

**Limits.** The portal builds the whole file in its memory before it sends anything. Per pod it builds one at a
time for people themselves and one for admins, so neither waits for the other. Each person, and each admin, has
one export at a time, and at most 32 of each kind are built or sent at once, or three of the largest. Beyond
that the answer is 429 with `Retry-After: 60`. A client has 15 minutes to fetch the file; one that takes
nothing for 45 seconds is cut off.

The files take at most 96 MiB of a pod's memory, compressed, and their buffers up to 15 MiB more. Until the
garbage is collected the heap can hold about twice that for a moment (183 MiB at most, measured with six of the
largest files stalled); `GOMEMLIMIT`, which the chart sets, keeps it within the pod's limit. Reading the keys
and revisions of the gateways for an export takes memory as on the page Audit log.

A file may have 16 MiB compressed, about half a million calls (100,000 calls had 36 MiB as JSON and 3.2 MiB
compressed). A larger one answers 507 `too_large` and nothing is exported. An admin still gets the sessions,
keys and actions by exporting without `journal_ids`; the sums, budget amounts and counters are then missing
too. Read the calls from the database:

```sql
\copy (SELECT * FROM journal_event WHERE caller_kind = 'person' AND caller_id = '9b1d…') TO 'calls.csv' CSV HEADER
```

Search and export need PostgreSQL 17 or later and a database with the encoding UTF8, whatever its locale; on
another they answer 501 `unsupported_database`.

## Answer a request

On the page Personal data, under Governance, as an admin:

1. **Find the person** by 2 to 254 characters of an id, a name or an e-mail address. A frame holds what the
   portal ties together: the calls of a sign-in, its address, the keys of that address. What you type goes into no
   address, no browser history and no log.

2. **Tick what is this person's.** The search only proposes. Two people can share a name, calls from before
   0.4.0 carry no name, and with separate app registrations in Entra ID and the default `people.idClaim` nothing
   in the portal links the journal id to the sign-in. Compare with your directory, and add ids from it by hand:
   after a change of `people.idClaim` the older months are under the old id. A wrong id hands someone else's
   data to the person; a missing one leaves data out.

3. **Tick other spellings of the name** ([names](#names)).

4. **Download data**, with a reason. It is stored: name your case, not the person. A reason with one of the ids
   or a name recorded for them is refused. The page then empties the confirmed ids for the next person; tick
   them again to erase the same one.

5. **Read `notes` and `incomplete`**, and the texts, before you hand the file over. Collect what is
   [outside the portal](#what-the-portal-holds) yourself.

Every export by an admin is recorded with the admin, the time and the reason, without the ids:

```sql
SELECT id, created_at, actor, reason, state FROM person_request WHERE kind = 'export' ORDER BY id;
```

`state` is `done`, `failed` for an export that ended midway, or `open` while it runs and after a pod stopped
in the middle. A person's own download is only in the log, as `own data exported`.

### Names

An owner that is only an e-mail address counts as the person when no name stands with it, or one of the
person's names. The portal knows the names of their sign-ins, calls and actions. An owner written in another way
("Berg, Anna") counts as someone else, and so does every named owner when the portal knows no name of the
person. Confirm such spellings on the page, up to 20. They are names, not ids: nothing is searched for them. In an
export they show in `ids`; an erasure keeps them with the ids and deletes them at the end.

### With the API

Bearer tokens only read, so a tool cannot do this with one. The routes need an admin's session, the
header `X-Portal-Request: 1` and JSON: `POST /api/v1/people/search` with `{"text"}`, and
`POST /api/v1/people/export` with

```json
{
  "journal_ids": ["9b1d…"],
  "sign_ins": [{ "subject": "Xk3…", "issuer": "https://id.example.org" }],
  "emails": ["anna.berg@example.org"],
  "names": ["Berg, Anna"],
  "reason": "Case 2026-114"
}
```

`POST /api/v1/erasures` takes the same ids and names with `actions` and, for the preview, `"preview": true`. The
answers are in [design.md](design.md#api).

### What an export does not find

- revisions and Secrets that hold only a name and no subject, from before subjects were recorded;
- the alert of a budget request that was deleted before it, when `alerts.retentionMonths` is longer than
  `keys.auditRetentionMonths`.

## Erase a person

**This is final.** Nothing in the portal brings the person back. What is left is still one person's history
under a random id such as `erased-6f1c…` in the calls and sums: someone who is alone in a cost centre can be
recognised in it.

### Before

1. **Remove the person's access at the identity provider**, or their calls start again under the real id. The
   erasure ends their sessions in the portal, but it blocks nobody.
2. **Settle what is open.** The portal refuses, and links to it, while the person owns a key that
   still works (give it another owner or revoke it) or has an open budget request of this
   month (decline it). The portal does not decide which application stops.
3. **Export first** if the person also wants their data. Afterwards it cannot be found.
4. **Find and confirm all ids**, as [for an export](#answer-a-request). A wrong id erases someone else. An id
   that is missing here stays, and needs an erasure of its own under another random id. An id that matches no
   call, sign-in, owner or budget is refused: it may be a typing error, or an ordinary
   word that would be removed from other people's texts. An e-mail address that stands only in a stored text is
   accepted.
5. **Has the e-mail address been given to someone else?** Then leave it out. The portal notices it only when
   the other person signed in, acted on a key, or stands in a key as its owner with another name.

### Preview and start

**Erase…** opens a preview that changes nothing:

![The dialog Erase a person: each confirmed id with the names recorded for it, the choice for what the person did as an admin, what changes, the keys only the e-mail address leads to, and what stays](images/erase-person.webp)

- **Each id with the names recorded for it.** A warning appears when different names stand with the ids, also
  with a single one: an id may be a colleague's, or the address was given on. Case, order and commas make no
  difference ("Linden, Mara" is "Mara Linden"); an abbreviated name does. The search marks such a frame too.
- What changes, and what [stays](#what-stays) and why.
- What refuses the start: working keys, open requests, unknown ids.
- **Look at these keys**: keys that would be changed although only the e-mail address leads to them, because
  their owner has no name, or only the address in its place, or a name that you confirmed and that no confirmed
  journal id or sign-in carries, or because the address is the contact of a group. Look at
  each of them. If one belongs to someone else, take the address or the spelling out.

Then choose, give a reason and type "erase":

- **What the person did as an admin or a key's owner**, such as a key they issued or a budget they set. Kept, the
  default, the name stays there until `keys.auditRetentionMonths` ends, so that the audit log still says who
  did it. Replaced, it reads `erased` there too. In both, the person is replaced where they are only mentioned:
  as owner, requester or in a budget's values.
- **Nobody removes their own trail.** Replacing is refused when one of the ids is of the admin who
  asks, their subject at an earlier issuer included. Another admin has to start it.
- **The reason** stays after the erasure. Name your case, not the person; a reason with one of the ids, or
  with a confirmed name or one recorded for the ids, is refused.
- **Note the random id** in your case if you may need it: the message after the start is the only
  place that shows it. The list of erasures never does, and the portal forgets which person it stood for. An
  admin who erases themselves does not get it, and the list leaves out how many calls and daily sums were
  theirs, because it carries their name.

### What happens then

The leader makes a first pass within a minute, then one every hour, because calls can still arrive. The
first pass that begins 24 hours after the first one is the last: it deletes the person's single calls and
the ids and names in `person_request`, and the state turns to `done`. The list on the page, and
`GET /api/v1/erasures`, show the progress, to readers too. The words in code below are those of the API; the page
says them in sentences.

| Place | Change |
|---|---|
| Single calls | the random id, no name; deleted by the last pass |
| Daily and monthly sums, FOCUS | the random id, no name; [the sums stay](#sums-and-late-records) |
| Budget tiers of the month | deleted by every pass |
| Carry-overs between tiers | `erased` in place of the journal id; the tiers and units stay |
| Sessions | deleted by every pass |
| Budget requests, raises, budget audit | `erased` as requester and in the budget's values; the person's own reasons read `[removed]` |
| Alerts of the person's requests | a neutral message |
| Keys and revisions | a former owner becomes `erased`; a group's contact address is removed |
| Texts, such as reasons and purposes | the ids (from 8 characters) and e-mail addresses read `[removed]`, whoever wrote the text |
| The person's own actions | with `replace` only: `erased` |

`erased` is the same word for everyone. The random id stands in the calls, the sums and the record of the
erasure only: beside a name that stays, for example in a key someone made for themselves, it would tell whose
history it is. Whoever watches the list of erasures and the sums at the same time can still guess it.

If a gateway's cluster cannot be read before the first pass, nothing changes. If it fails later, the database
part goes on, and the erasure stays open and tries again every 10 minutes. It keeps the ids
until every cluster has answered in the last pass, without a time limit. `errors` counts what went wrong in the
last pass: `gateway_unavailable`, `changed_meanwhile` (a key was changed at the same moment; the next pass
repeats it) or `internal`. The portal's log has the details. The gauges `person_erasures_open` and
`person_erasures_oldest_seconds` show an erasure that is stuck: alert on an age over 26 hours.

The leader checks for working keys and open requests again before its first change. If it finds one, the
erasure ends as `failed`, with their number under `working_key` and `open_request` in `errors`. The ids are
deleted and nothing was changed: the preview names what to settle, then start again. After the first change
an erasure never fails for good.

### What stays

`left` counts what the portal found and did not change:

| Code | What it is |
|---|---|
| `own_actions` | what the person did, with `actions` `keep` |
| `shared_address` | keys and revisions with an e-mail address that someone else has used too (the rule of [the export](#what-an-export-shows)), or that stands with an owner's name that is none of the person's names, or with an ambiguous owner. The portal does not guess whose they are and changes nothing that only the address leads to |
| `working_keys` | a key the person got after the start. Its owner stays until the key ends or gets another one |
| `foreign_keys` | keys the portal does not manage |
| `unreadable` | Secrets, revisions or budget amounts that are damaged |
| `missing_gateways` | gateways that were taken out of the values during the erasure. Their keys and revisions still name the person |
| `budget_amounts` | an amount for this person, written by hand: remove it where it was written, or the next change by hand puts the id into the audit log again |
| `unknown_budget_entries` | an id in a budget entry that `budgets.entries` does not map to a person |
| `other_sign_ins` | sign-ins with the same journal id that were not among the ids |
| `monthly_sums` | monthly sums without daily ones, which no release of the portal leaves behind |

What stays because of a name that nobody confirmed ([names](#names)) ends with `keys.auditRetentionMonths`.

A subject or journal id that stands only in a text, such as the purpose of someone else's key, matches
nothing the portal knows. The start refuses it, and it stays in that text: edit the text.

Not counted, because the portal cannot see it:

- names in free text, key names, key metadata and cost centres, and ids shorter than 8 characters in texts;
- revisions and Secrets that hold only a name and no subject;
- the counters of the rate limit service, which end with the month;
- everything [outside the portal](#what-the-portal-holds), and the portal's own log.

**A person who keeps calling after the erasure** starts as someone new in the portal, but their counters at the
rate limit service go on until the month ends. If their budget tier changes again in that month, use that was
[carried over](budgets.md#a-change-of-tier) before the erasure can be carried over a second time, and they are
refused too early. Nothing links them to what was recorded, and that is the point of the erasure: remove their access
first ([Before](#before)), or credit the budget.

**Someone else's export** can show the erased person's name in a text afterwards: the portal removes names it
knows, and it no longer knows this one.

### Sums and late records

Costs, calls and token counts per month, cost centre, model, client, gateway and metadata stay equal. Two
exceptions, and both only where they apply:

- **Several ids become one.** Two rows of one day can then meet in one, and FOCUS computes some columns from
  the merged row. The tag `agentgateway/unpriced` and the `ChargeDescription` then speak for both. If one of
  the two had more cache tokens than input tokens, the `ConsumedQuantity` of the uncached input tokens
  changes, because it never falls below 0. Costs do not change.
- **A record that is sent again after the last pass counts twice.** The portal recognises a repeat by the
  single call, and the last pass deletes those. The call and its cost are then added once more, under the real
  id. A second erasure moves them to a random id but **does not take the cost back out**. Gateways and Collectors
  repeat a record within minutes as a rule; a Collector with a queue on disk can do it after a day.

A **new** call that arrives after the last pass appears under the real id too and needs a second erasure. It
counts once.

`PrincipalId` and the tag `agentgateway/caller` change in months that are closed. A tool that reads the FOCUS
export must replace those months, not add to them. Files in a bucket keep the old id until
[an export with `MONTHS_BACK=12`](focus-export.md#first-fill-and-repair) replaces them after the erasure is
done; older files and object versions you delete yourself.

### Backups

A restore brings the person back, and the portal cannot know it: keep your own list of the erasures since
your oldest backup, and repeat them after a restore. Deleted rows also stay in Postgres' files until `VACUUM`
and in the WAL archive until it expires. Revisions and Secrets are in the backup of the cluster, not of the
database.

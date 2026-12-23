# Personal data

What the portal stores about a person, for how long, and how to answer someone who asks for it (RFC
[#242](https://github.com/mahauber/agentgateway-portal/issues/242)). Whether an answer satisfies a law
is for the operator to decide.

- A signed-in person downloads their own data on My usage with **Download my data**.
- An admin [exports the data of anyone](#answer-a-request), after a search for the person's ids.
- The portal cannot remove a person yet; the [retention](#what-the-portal-holds) ends most data on its
  own.

## What the portal holds

A person has two ids. The **journal id** is the value of the claim `people.idClaim` (default `sub`) in the
token the gateway checked. The **sign-in** is the `sub` of the portal's own sign-in with its issuer. They
can differ ([ADR-023](decisions/ADR-023-one-claim-names-a-person-at-the-gateway-and-the-portal.md)). An
e-mail address names a person only as the owner of a key.

| Place | What it holds | How long | Part of the export |
|---|---|---|---|
| Table `journal_event` | journal id, name, cost centre, client, time and trace id of each call | the current month and `journal.eventRetentionMonths` before it (default 1) | `calls` |
| Table `journal_daily` | journal id, newest name, cost centre, sums per day | `journal.dailyRetentionMonths` (default 13) | `daily_sums` |
| Table `journal_monthly`, view `usage_monthly` | the same per month | follows the daily sums | `monthly_sums` |
| Table `auth_session` | subject, name, e-mail address, groups, roles, person id, the ID token | the session, at most `sessionMaxAge` (default 10h); an ended one is deleted at the next sign-in of anyone | `sessions` |
| Key Secrets | the owner (e-mail address, subject, name); the name of who issued or last rotated the key, and why | until the key is removed | `keys` |
| Revision ConfigMaps of keys | who acted, the owner before and after, the sign-ins found for an owner, reason and message | `keys.auditRetentionMonths` (default 13); the last ones of a key name stay, [without people](compatibility.md#revision-configmaps) once the key has no Secret | `key_actions` |
| Table `budget_audit` | who acted, the journal id in the budget's values, the reason | `keys.auditRetentionMonths` | `budget_actions` |
| Tables `budget_request`, `budget_raise` | who asked and who decided, the journal id in the budget's values, reasons | `keys.auditRetentionMonths` | `budget_requests`, `raises` |
| ConfigMaps `budget-amounts-<gateway>`, `budget-defaults-<gateway>` | an amount for one person, if someone wrote one by hand; the portal applies none | until it is removed there | `budget_amounts` |
| Counters of the rate limit service | the journal id in the counter's key | the month | `budget_counters`, this month's use |
| Table `alert` | for a request for more budget: the requester's name and reason in the message | `alerts.retentionMonths` (default 13) | `alerts` |
| Table `person_request` | the admin who exported someone's data, when and why, never whose | `keys.auditRetentionMonths` | `person_requests`, those the person made as an admin |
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
- An owner who is only an e-mail address counts as the person unless the key's owner is
  [ambiguous](design.md#key-storage). Past revisions that name only the address are left out when the portal
  has seen the address with a sign-in that is not among the ids: in a session, a binding, a key someone
  created for themselves, an action or a budget request as the key's owner, or an action by someone with the
  name recorded for the owner. `notes` says when something was left out for that reason. The name recorded for
  an own key reads `[removed]` unless it is a name of the person's sign-ins, calls or actions. Revisions without `actor_role` do not say whether an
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

There is no page for this yet. The routes are for admins only and need a session, so call them from the
browser's console on a page of the portal, signed in as an admin.

1. **Find the ids.** The search takes 2 to 254 characters of an id, a name or an e-mail address. It is a
   `POST`, so that the address reaches no access log.

   ```js
   const post = (path, body) =>
     fetch(`/api/v1/people/${path}`, {
       method: "POST",
       headers: { "Content-Type": "application/json", "X-Portal-Request": "1" },
       body: JSON.stringify(body),
     });
   await (await post("search", { text: "anna.berg@example.org" })).json();
   ```

2. **Confirm them.** The search only proposes. Two people can share a name, calls from before 0.4.0 carry no
   name, and with separate app registrations in Entra ID and the default `people.idClaim` nothing in the
   portal links the journal id to the sign-in. Compare with your directory, and add ids from it by hand:
   after a change of `people.idClaim` the older months are under the old id. A wrong id hands someone else's
   data to the person; a missing one leaves data out.

3. **Export the ids you confirmed.** Leave out what the person does not have. The reason is stored: name your
   case, not the person.

   ```js
   const res = await post("export", {
     journal_ids: ["9b1d…"],
     sign_ins: [{ subject: "Xk3…", issuer: "https://id.example.org" }],
     emails: ["anna.berg@example.org"],
     reason: "Case 2026-114",
   });
   if (!res.ok) throw new Error(await res.text());
   const link = document.createElement("a");
   link.href = URL.createObjectURL(await res.blob());
   link.download = "person-export.json";
   link.click();
   ```

4. **Read `notes` and `incomplete`**, and the texts, before you hand the file over. Collect what is
   [outside the portal](#what-the-portal-holds) yourself.

Every export by an admin is recorded with the admin, the time and the reason, without the ids:

```sql
SELECT id, created_at, actor, reason, state FROM person_request ORDER BY id;
```

`state` is `done`, `failed` for an export that ended midway, or `open` while it runs and after a pod stopped
in the middle. A person's own download is only in the log, as `own data exported`.

Not found by an export:

- revisions and Secrets that hold only a name and no subject, from before subjects were recorded;
- the alert of a budget request that was deleted before it, when `alerts.retentionMonths` is longer than
  `keys.auditRetentionMonths`.

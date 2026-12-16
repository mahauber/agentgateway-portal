# ADR-014: Mine, a read-only page for every signed-in person

## Status

Accepted

## Date

2026-12-16

## Context

Until now only admins used the portal: a signed-in person without the admin claim got 403 on
every route but `GET /api/v1/me` and a page that said the portal was for admins. A person whose
budget was used up got 429 from the gateway and had nowhere to see what they had spent, and a
person who owned a key (issue [#92](https://github.com/mahauber/agentgateway-portal/issues/92))
could not see it.

RFC [#48](https://github.com/mahauber/agentgateway-portal/issues/48) proposed a self-service view
of usage and budgets and an admin view of callers and cost centres. The owner split it on
2026-12-12 (amounts, requests and raises to
[#62](https://github.com/mahauber/agentgateway-portal/issues/62)), decided on identity, display
names and budget state on 2026-12-14, moved the admin view to
[#138](https://github.com/mahauber/agentgateway-portal/issues/138) on 2026-12-16 and accepted the
RFC on 2026-12-16 with the decisions below.

## Decision

- **Every signed-in person may open the page Mine.** It is read-only. The routes
  `GET /api/v1/me/usage` and `GET /api/v1/me/keys` answer every signed-in person; every other route
  keeps its admin check. The server takes the person from the session (or a tool's bearer token)
  alone, never from a query parameter, a header or the body.
- **Own usage** is the journal's calls of the caller kind `person` whose caller is the subject of
  the sign-in, through every gateway, for one month at a time: the current month or one of the 13
  before it, in total, by model and by day and model. No CSV; the FOCUS export stays the one
  download, for admins.
- **Identity**: the journal holds the `jwt.sub` of the token the gateway checked, the session the
  `sub` of the portal's sign-in. Both must be the same subject of the same issuer, which the
  documentation names as a requirement; the portal does not guess a mapping.
- **Budgets**: usage only until #62 is built. Mine shows no amount and no remainder of a person's
  or cost centre's budget, and the rate limit service is not asked.
- **My keys** lists, read-only, the keys whose owner is the person: an owner of the kind `person`
  with the e-mail address of the sign-in, of the kind `group` with an e-mail address among the
  values of the person's groups claim (`oidc.groupsClaim`, default `groups`, read at sign-in and kept
  with the session), or of the kind `subject` with the subject and issuer of the sign-in. Each key
  shows its spend and calls of the month, its own budget from its metadata, expiry and a due
  rotation. The matching lives in one function, `identity.Contact.Includes`, which #96 reuses when
  people create, rotate and revoke their own keys on the same page.
- **The UI** shows a person who is not an admin the sidebar with Mine alone and Mine as the start
  page; admin pages say they are for admins. Admins find Mine last in their sidebar.

## Rationale

- Taking the person from the session only means no route has a parameter that could name someone
  else, so there is nothing to check per parameter; a test walks every route the code registers and
  fails when one besides the three `/me` routes answers a person who is not an admin.
- The journal's daily sums are keyed by caller kind, caller and day first, so one person's month is
  a range of the primary key; no new index or aggregate was needed (measured in
  [scale.md](../scale.md#mine-rfc-48)).
- Matching a group by e-mail address follows the owner of #92, which names a group by its address;
  providers that put group addresses into a claim (or a mapper that does) work without a lookup at
  view time.

## Alternatives considered

- **A `caller` parameter checked against the session.** Rejected: one missing check would show
  another person's usage, which the RFC names as the main risk.
- **Asking the rate limit service for the budget state with zero hits.** Decided against for now
  (2026-12-16): until #62 the portal knows no amount for people and cost centres.
- **A CSV of the own usage.** Dropped by the owner; the FOCUS export is the download.
- **Matching groups by name instead of e-mail address.** The owner field of #92 has no group name to
  match; it would need a second owner kind.

## Consequences

- The portal is open to every employee who can sign in; the load of Mine adds two reads of the
  journal per page view, each on one person's or a few keys' rows.
- A provider with pairwise subjects per client, or a gateway that trusts another issuer than the
  portal, leaves Mine without calls; the portal cannot tell.
- A group owner matches only when the groups claim carries the group's e-mail address.
- Sessions keep the groups of the sign-in (session migration 003); a change of a person's groups
  reaches the portal at the next sign-in, as the admin claim does.
- The routes, their fields and the open set of routes for people who are not admins are contracts
  of [compatibility.md](../compatibility.md#http-api).

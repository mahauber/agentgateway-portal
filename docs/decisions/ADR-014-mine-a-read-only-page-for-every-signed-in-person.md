# ADR-014: Mine, a read-only page for every signed-in person

## Status

Accepted

Note of 2026-12-16 (issue [#169](https://github.com/mahauber/agentgateway-portal/issues/169)): the
page Mine is now called My usage, at `/my-usage`; its API stays under `/api/v1/me/`. The decision
below is unchanged.

Note of 2026-12-17: the owner changed the decision of #161 on matching groups. A group owner now
matches a value of the groups claim exactly, case and every `/` included; the comparison without
regard to case and to one leading `/` described below no longer applies.

Note of 2026-12-20 (RFC [#192](https://github.com/mahauber/agentgateway-portal/issues/192),
[ADR-019](ADR-019-bind-person-owners-to-their-sign-in.md)): an owner of the kind `person` is bound
to the subject and issuer of the portal's sign-in that holds its e-mail address, and from then on
matches by them only; the matching by e-mail address below holds until the key is bound.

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
  the sign-in, through every gateway, for one month at a time: the current month or one of the 12
  before it, 13 months as in the admin view of #138, in total, by model and by day and model. No CSV; the FOCUS export stays the one
  download, for admins.
- **Identity**: the journal holds the `jwt.sub` of the token the gateway checked, the session the
  `sub` of the portal's sign-in. Both must be the same subject of the same issuer, which the
  documentation names as a requirement; the portal does not guess a mapping.
- **Budgets**: usage only until #62 is built. Mine shows no amount and no remainder of a person's
  or cost centre's budget, and the rate limit service is not asked.
- **My keys** lists, read-only, the keys whose owner is the person: an owner of the kind `person`
  with the e-mail address of the sign-in, of the kind `group` whose new field `group` equals one of
  the values of the person's groups claim (`oidc.groupsClaim`, default `groups`, read at sign-in and kept
  with the session), without regard to case and to one leading `/` on either side, so that
  Keycloak (names, paths), Entra ID (object IDs, names) and AD FS (`DOMAIN\group`) all work (owner
  decision on #161, 2026-12-16, replaced on 2026-12-17 by an exact comparison, see Status; a group owner without `group`, from before, by its `email`), or of the
  kind `subject` with the subject and issuer of the sign-in. Each key
  shows its spend and calls of the month, its own budget from its metadata, expiry and a due
  rotation. The matching lives in one function, `identity.Contact.Includes`, which #96 reuses when
  owners rotate and revoke their keys and choose their alert channel on the same page; creating keys
  stays with admins ([ADR-015](ADR-015-owners-keep-their-keys-on-mine.md)).
- **The UI** shows a person who is not an admin the sidebar with Mine alone and Mine as the start
  page; admin pages say they are for admins. Admins find Mine last in their sidebar.

## Rationale

- Taking the person from the session only means no route has a parameter that could name someone
  else, so there is nothing to check per parameter; a test walks every route the code registers and
  fails when one besides the three `/me` routes answers a person who is not an admin.
- The journal's daily sums are keyed by caller kind, caller and day first, so one person's month is
  a range of the primary key; no new index or aggregate was needed (measured in
  [scale.md](../scale.md#my-usage-rfc-48)).
- Matching a group by the value the identity provider puts into its groups claim works without a
  lookup at view time and without knowing the provider: the admin enters the value as the claim
  carries it. It goes into a field of its own, `group`, so that `email` stays an e-mail address,
  the group's contact (owner decision on #161).

## Alternatives considered

- **A `caller` parameter checked against the session.** Rejected: one missing check would show
  another person's usage, which the RFC names as the main risk.
- **Asking the rate limit service for the budget state with zero hits.** Decided against for now
  (2026-12-16): until #62 the portal knows no amount for people and cost centres.
- **A CSV of the own usage.** Dropped by the owner; the FOCUS export is the download.
- **The group value in `email`**, tried first on #161: it left a field named `email` holding
  names and IDs. Rejected by the owner for the field `group`.
- **Matching groups by e-mail address only**, as the owner of #92 first named groups. Rejected on
  #161: Keycloak sends names or paths, Entra ID object IDs. **Parsing values** (the last segment
  of a path, a name without its `DOMAIN\`) was rejected too: it makes groups of the same name in
  different places match.

## Consequences

- The portal is open to every employee who can sign in; the load of Mine adds two reads of the
  journal per page view, each on one person's or a few keys' rows.
- A provider with pairwise subjects per client, or a gateway that trusts another issuer than the
  portal, leaves Mine without calls; the portal cannot tell.
- A group owner matches only the exact value of the claim, case and every `/` included (since
  2026-12-17; before, case and one leading `/` were ignored); an admin who enters `search-team`
  for Keycloak's `/platform/search-team`, or `/search-team` for a claim without full paths, gets
  no match.
- Sessions keep the groups of the sign-in (session migration 003); a change of a person's groups
  reaches the portal at the next sign-in, as the admin claim does.
- The routes, their fields and the open set of routes for people who are not admins are contracts
  of [compatibility.md](../compatibility.md#http-api).

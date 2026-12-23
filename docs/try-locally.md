# Try it locally

With [mise](https://mise.jdx.dev) and Docker, a clone of this repository brings up a demo on a
kind cluster of its own, `agp-demo`, with agentgateway, Postgres, a stub model upstream that never
calls a real model, and a test OpenID provider:

```bash
mise trust && mise install
mise run demo -- --release 0.4.0
```

`--release` installs the published chart and image of that version after verifying both with
cosign; without it the portal is built from the working tree. The task seeds a few keys (one
rotated, one revoked, one near its budget, one owned by a group and due for rotation, all with
metadata) and model calls through the gateway, defines two alert channels that point at an address
that does not exist, so that their alerts show as failed, adds calls of the previous month for the
cost page and calls of people and applications for the pages Usage and My usage straight to the
journal, then prints the URLs: the portal at
`http://localhost:31080`, where you sign in as `admin1` on the test provider's page without a
password, and the gateway at `http://localhost:31082/v1`. The provider runs at
`http://issuer.localtest.me:31081`, so the machine needs public DNS for `localtest.me`, and the
ports 31080 to 31083 must be free. The demo uses its own kubeconfig file and touches no other
cluster. `mise run demo:down` deletes it.

`mise run demo -- --superset` (also with `--release`) adds Apache Superset with the
[FOCUS dashboard](superset.md) of `superset/assets`, reading the demo's FOCUS rows through the
role `focus_reader`. It opens at `http://localhost:31083/superset/dashboard/focus-costs/`: sign in
with OIDC on the same test provider as `admin1`, who gets Superset's role `Admin`. One demo key
also calls the model `chat-preview`, which has no price, so the chart "Calls without a price" has
rows. Superset pulls about 700 MB of image and needs about 1 GiB more memory; on a demo cluster
from before port 31083 was mapped, run `mise run demo:down` first.

The screenshots of the portal below are taken from `mise run demo -- --release 0.4.0 --superset`,
the published release 0.4.0 against a real agentgateway, in the dark theme. The ones under
[Screenshots](https://github.com/mahauber/agentgateway-portal#screenshots) in the README are
rendered from fixtures by `mise run screenshots`.

<details markdown="1">
<summary>Key list, key page, calls, usage, audit log, cost data, alerts and My usage of the demo</summary>

The key list with owners, a rotation in progress, a due rotation, a budget at 89 % and the spend of
a revoked key:

![The key list of the demo of release 0.4.0 in the dark theme: the sidebar in the sections Access, Usage and costs, Governance and Personal, four virtual keys with their owners admin1, bound to a sign-in, employee1, not yet bound, and the group Search team, a box that needs attention for ci-nightly rotating with the old key valid until 29 Dec 2026, support-triage at 89 % of its budget and team-search due for rotation since 17 Dec 2026, and December spend €1.24 of it €0.08 by revoked keys](images/demo/demo-keys.jpg)

The page of support-triage with its spend, calls and tokens of the month and its owner, metadata
and alert channel:

![The key page of support-triage of release 0.4.0 in the dark theme: €0.89 of €1.00 spent in December, 50 calls, 55 k tokens split into uncached input, output, cache read and cache write, and the details with the owner employee1, not yet bound to a sign-in, the metadata environment production and project service-desk, a hard budget, no rotation reminder and alerts to service-desk at 80 and 100 % of the budget](images/demo/demo-key-detail.jpg)

The call log, one row per model call from the journal:

![The Calls page of the demo of release 0.4.0 in the dark theme: the newest model calls of ci-nightly to code-medium with caller, client, tokens, cost, status and duration, filters for time range, kind of caller, cost centre, model, client, project and environment](images/demo/demo-calls.jpg)

The people who called the gateway in December, ranked by cost:

![The Usage page of the demo of release 0.4.0 in the dark theme on the tab People for December 2026: five people, €0.81, 154 requests, a top-5 chart by cost led by employee2, and a table with name and subject, cost, change against November, tokens, requests, top model and last call](images/demo/demo-usage.jpg)

The audit log of the seeded actions and of what the portal did on its own:

![The audit log of the demo of release 0.4.0 in the dark theme: five keys created, a budget raised, a rotation and a revocation by admin1, a rotation of team-search due by system, and the owner of ci-nightly and of bi-notebooks bound to the sign-in of admin1 by portal, with filters for keys and budgets, month, action and person](images/demo/demo-audit.jpg)

The cost data of the synthetic November month with the FOCUS preview:

![The cost data page of the demo of release 0.4.0 in the dark theme for November 2026: 1,464 rows, 787 calls and €5.64 from virtual keys, people and applications, 20 calls without a price, filters for project and environment, and the first FOCUS rows by token direction and cache action](images/demo/demo-costs.jpg)

The alert channels and the alerts sent to them; the demo's channels point at an address that does
not exist:

![The Alerts page of the demo of release 0.4.0 in the dark theme: the signed webhook channels search-team and service-desk with a test button each, and two failed alerts, the due rotation of team-search and the 80 % budget threshold of support-triage, with their messages, the lookup error and the number of tries](images/demo/demo-alerts.jpg)

My usage as employee1, who is not an admin, with the keys they own:

![The page My usage of the demo of release 0.4.0 in the dark theme signed in as employee1, scrolled to the end: their own calls of 1 to 7 December by day and model, and My keys with support-triage owned by employee1 at 89 % and team-search owned by the group Search team with its rotation due, each with Rotate, Alerts and Revoke](images/demo/demo-mine.jpg)

</details>

The FOCUS dashboard in Superset from `mise run demo -- --superset`, signed in as `admin1`, taken
with release 0.3.0; with 0.4.0 it looks the same:

![The Superset dashboard FOCUS costs of the demo: filters for charge period, cost centre, gateway and key metadata, cost per month for November and December 2026, cost per cost centre as a donut, and tables of cost and tokens per model, chat-preview without a price at 0, and per key](images/demo/superset.jpg)

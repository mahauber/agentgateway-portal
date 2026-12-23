# FOCUS dashboards in Apache Superset

The FOCUS rows of Portal for agentgateway can be read by any SQL tool through the views
`focus_v1_5` and `focus_v1_4`, and the journal's monthly sums through the view `usage_monthly`. For
Apache Superset this repository carries a dashboard as code: the database connection, a dataset on
`usage_monthly` that the five charts read, a dataset on `focus_v1_5` for charts of your own, and the
dashboard `FOCUS costs`, in the format of Superset's asset import. The decision and its
alternatives are in [ADR-002](decisions/ADR-002-focus-dashboards-for-superset-as-code.md).

What the repository ships is the assets under `superset/assets`, the role's SQL
`superset/focus-reader.sql` and this page. Superset itself, the Superset Kubernetes Operator and
the Bun image of the import Job appear only in the kind test (`mise run test:kind -- --superset`)
and the demo (`mise run demo -- --superset`, see [Try it locally](try-locally.md));
installing Superset is the job of whoever runs the platform, and this page assumes one that runs.

Tested with Superset 6.1.0 (`apache/superset:6.1.0-dev`) on the Superset Kubernetes Operator 0.4.0
and PostgreSQL 19 ([supported-versions.md](supported-versions.md)).

## What the dashboard shows

| Chart | Type | Reads from `usage_monthly` |
|---|---|---|
| Cost per month | bar chart | `SUM(cost)` per calendar month (UTC) |
| Cost per cost centre | donut | the same per `cost_center`; calls without one form an empty slice |
| Cost per model | table | cost and tokens per `model`, the model name the caller asked for |
| Cost per key | table | cost and tokens per `caller` of the rows whose `caller_kind` is `virtual_key` |
| Calls without a price | table | tokens and cost per caller and model of the monthly sums with at least one call to a model without a price, which the journal records at 0 |

The charts read `usage_monthly`, the journal summed per month, caller kind, caller, cost centre,
model, upstream model, client, gateway and set of key metadata and kept exact with every write
([compatibility.md](compatibility.md#monthly-sums)), and not the FOCUS view: at 100,000 people a
chart over 13 months of `focus_v1_5` took 14 s to over a minute, over `usage_monthly` under a second
([scale.md](scale.md)). Their sums of cost and tokens equal those of `focus_v1_5`. The dashboard
filters by month, cost centre, gateway and key metadata; a time range counts whole months whose
first day lies in it. The dataset `usage_monthly` offers the metrics `cost` (`SUM(cost)`), `tokens`
(`SUM(input_tokens + output_tokens)`), `calls` and `unpriced_calls`, every column of the view, and
the calculated column `key_metadata` (`tags::text`).

The costs are estimates from the gateway's price catalog. A chart that adds them to the provider's bill
counts the same calls twice ([gateway.md](gateway.md#estimates-not-the-invoice)).

`tags` holds a key's metadata as one `jsonb` object of names to values, `{}` for calls without any,
and is part of the monthly sums' key. A filter in Superset compares a column with the values picked
(`IN`), so the filter Key metadata works on `key_metadata`, each set of metadata as JSON text such as
`{"project": "search", "environment": "prod"}` (Postgres writes the names of a `jsonb` object
shortest first). It lists the sets that have calls; to see every set that holds one value, type the
value into the filter, which searches all values, and pick the sets it finds. Each row belongs to
one set, so the sums stay exact whatever is picked. A chart per metadata name needs a calculated
column such as `tags ->> 'project'`; add it to
`superset/assets/datasets/agentgateway-portal/usage_monthly.yaml` before packing, since the next
import overwrites a column added in Superset's UI. The dataset
`focus_v1_5` stays for charts of your own on the FOCUS rows: it offers the metrics `cost`
(`SUM("BilledCost")`) and `tokens` (`SUM("ConsumedQuantity")`), every column of the view,
including `SubAccountId`, `SubAccountName` and `SubAccountType` of the gateway, and the
calculated columns `caller`, `caller_kind`, `cost_center`, `client`, `gateway`, `unpriced`,
`model_id` and `token_direction` from `Tags` and `SkuPriceDetails`. Such a chart computes the view
for every row it reads; give it a time range of a month or two, not "No filter".

## 1. A role that reads only the views

[`superset/focus-reader.sql`](https://github.com/mahauber/agentgateway-portal/blob/main/superset/focus-reader.sql) creates the login role `focus_reader`,
or updates it when it exists, and grants it `SELECT` on `focus_v1_5`, `focus_v1_4` and
`usage_monthly` and `USAGE` on their schema; nothing else. The views run with the rights of their
owner, the portal's login, so the role reads them without any right on the journal's tables. Its
transactions are read-only by default (`default_transaction_read_only`); the grants, not that
setting, are what keeps it from writing. It may hold at most 10 connections at once (`CONNECTION
LIMIT`) and Postgres cancels any of its statements after 60 seconds (`statement_timeout`), so that a
chart or a query in SQL Lab cannot hold the journal's database for long; `--set
connection_limit=<n>` and `--set statement_timeout=<duration>` choose other values. The script
also sets `agentgateway_portal.billing_currency` on the role to `--set currency=<code>`, default
`USD`, so that `BillingCurrency` in Superset is the portal's `currency`
([gateway.md](gateway.md#currency)); pass the same code as the chart value, and run the script
again after changing it. Superset holds a
connection for each query it runs at once, in its web workers and, with asynchronous queries, its
Celery workers; size the limit to that, and keep it plus the portal's pools (`pool_max_conns` per
replica) below the server's `max_connections`.

Run it in the portal's database as a role that may create roles and owns the views (or grant the
views as their owner in a second step):

```bash
psql "postgres://<admin>@<host>:5432/<portal database>" \
  --set password='<a new password>' --set currency=<currency> --file superset/focus-reader.sql
```

`--set schema=<schema>` grants a schema other than `public`, for a portal whose login has another
schema first in its `search_path`; set the same `schema` in
`superset/assets/datasets/agentgateway-portal/focus_v1_5.yaml`. The password goes to the server as
part of an `ALTER ROLE` statement; use `\password focus_reader` in `psql` instead where statements
are logged.

The views take `BillingCurrency`, `BillingAccountId`, `BillingAccountName` and the provider names
from session settings that the portal sets for its export. A query by any other client sees the
defaults (`EUR`, `agentgateway`) unless its role sets them, as the script does for
`BillingCurrency`. `SubAccountName` of `focus_v1_5` is the gateway's display name
from the portal's configuration; a query by any other client sees the gateway's name there until
the role sets `agentgateway_portal.gateway_display_names` to a JSON object of gateway names and
display names. The setting must be valid JSON: with anything else every query on `focus_v1_5`
that reads `SubAccountName`, `SELECT *` included, fails with `invalid input syntax for type json`.
When the portal's `focus.*` values differ, set them on the role:

```sql
ALTER ROLE focus_reader SET agentgateway_portal.billing_account_id = '<focus.billingAccountId>';
ALTER ROLE focus_reader SET agentgateway_portal.billing_account_name = '<focus.billingAccountName>';
ALTER ROLE focus_reader SET agentgateway_portal.provider_name = '<focus.providerName>';
ALTER ROLE focus_reader SET agentgateway_portal.gateway_display_names = '{"default": "Production"}';
```

These settings apply to every row a query returns, past months included: a changed display name
shows as `SubAccountName` of earlier months too, as a changed billing account or provider name
does, while FOCUS StringHandling asks to keep the earlier value there (a known deviation,
[compatibility.md](compatibility.md#focus-export)). When past months must keep the earlier display
name, set up the gateway under the new display name as a new gateway, with a `name` of its own.

Superset must reach the database: a NetworkPolicy in front of Postgres has to admit Superset's web
server and, if you use them, its Celery workers.

## 2. Pack the assets

```bash
mise run superset:pack -- --database-uri 'postgresql+psycopg2://focus_reader@<host>:5432/<portal database>'
```

writes `bin/superset-focus-assets.zip`. The URI names the user without a password; the bundle
carries it masked, and the import asks for the password. The task parses every file under
`superset/assets` and checks that the dataset names the database, each chart the dataset and the
dashboard its charts. Superset needs the driver of the URI's scheme in its image: `psycopg2` is in
the `-dev` images, not in the lean ones.

## 3. Import

`POST /api/v1/assets/import/` takes the ZIP as `bundle` and the password of `focus_reader` in
`passwords`, keyed by the file of the connection. It creates or overwrites every asset of the
bundle by UUID: the dashboard, its charts, the dataset and the connection. Changes made in
Superset's UI to them are lost at the next import; make them in `superset/assets/` instead. Assets
of your own that are not in the bundle stay as they are.

The API takes a bearer token from `/api/v1/security/login` and, for the import, a CSRF token with
its session cookie:

```bash
SUPERSET=https://superset.example.org
TOKEN=$(curl -s "$SUPERSET/api/v1/security/login" -H 'content-type: application/json' \
  -d '{"username": "<user>", "password": "<password>", "provider": "db"}' | jq -r .access_token)
CSRF=$(curl -s -c cookies.txt "$SUPERSET/api/v1/security/csrf_token/" \
  -H "authorization: Bearer $TOKEN" | jq -r .result)
curl -s -b cookies.txt "$SUPERSET/api/v1/assets/import/" \
  -H "authorization: Bearer $TOKEN" -H "x-csrftoken: $CSRF" -H "referer: $SUPERSET/" \
  -F bundle=@bin/superset-focus-assets.zip \
  -F 'passwords={"databases/agentgateway-portal.yaml": "<password of focus_reader>"}'
```

[`hack/superset-import.ts`](https://github.com/mahauber/agentgateway-portal/blob/main/hack/superset-import.ts) does the same with the passwords read from
files; the kind test runs it as a Job:

```bash
bun run hack/superset-import.ts --url "$SUPERSET" --bundle bin/superset-focus-assets.zip \
  --username <user> --password-file <file> --database-password-file <file>
```

The user needs the right to import, which Superset's role `Admin` has, and a password: the login
API accepts users of Superset's own database (`provider: db`) also when people sign in through
OAuth. Create one with `superset fab create-admin` where sign-in goes through OIDC only.

The kind test takes two shortcuts that an installation should not copy: Superset signs in with the
portal's own OIDC client of the test provider, and the import runs as a local admin `importer`
whose password the `superset init` Job sets. A real installation registers a client of its own for
Superset at its identity provider, and gives the import credentials of their own, kept in its secret
store and limited to what the import needs.

## 4. Sign-in and roles through OIDC

Who may see the dashboard is Superset's business. With an OpenID provider, Flask-AppBuilder needs a
security manager that reads the ID token's claims; the kind test uses this in `superset_config.py`
(through the operator's `spec.config`) and maps the group `platform-admin` to `Admin`:

```python
import os

from flask_appbuilder.security.manager import AUTH_OAUTH
from superset.security import SupersetSecurityManager


class OIDCSecurityManager(SupersetSecurityManager):
    def get_oauth_user_info(self, provider, resp):
        claims = resp["userinfo"]
        return {
            "username": claims["preferred_username"],
            "email": claims.get("email", ""),
            "first_name": claims.get("given_name", ""),
            "last_name": claims.get("family_name", ""),
            "role_keys": claims.get("groups", []),
        }


CUSTOM_SECURITY_MANAGER = OIDCSecurityManager
AUTH_TYPE = AUTH_OAUTH
AUTH_USER_REGISTRATION = True
AUTH_USER_REGISTRATION_ROLE = "Public"
AUTH_ROLES_SYNC_AT_LOGIN = True
AUTH_ROLES_MAPPING = {"platform-admin": ["Admin"]}
OAUTH_PROVIDERS = [
    {
        "name": "oidc",
        "icon": "fa-key",
        "token_key": "access_token",
        "remote_app": {
            "client_id": "<client id>",
            "client_secret": os.environ["OIDC_CLIENT_SECRET"],
            "server_metadata_url": "<issuer>/.well-known/openid-configuration",
            "client_kwargs": {"scope": "openid profile email", "code_challenge_method": "S256"},
        },
    }
]
```

Authlib validates the ID token against the provider's keys and puts its claims into
`resp["userinfo"]`. People without a mapped group get the empty role `Public` and see nothing. For
readers of the dashboard who should not administer Superset, create a role with access to the
dataset and the dashboard and map a group to it.

## 5. In production

What follows was read in the defaults of Superset 6.1.0 (`superset/config.py` of the image) and
measured with the load test of [scale.md](scale.md); it is advice, the repository configures none of
it.

**A read replica.** Superset should not read from the database the journal writes to. With
CloudNativePG, give the cluster a replica (`instances: 2` or more) and point the connection at the
read-only Service `<cluster>-ro` instead of `<cluster>-rw`; any streaming replica works the same way.
The role `focus_reader`, its password, its settings and the views reach the replica with the WAL, so
`superset/focus-reader.sql` runs on the primary only. A replica lags by its replication delay, and a
long query there is cancelled when replay needs rows it still sees (`canceling statement due to
conflict with recovery`, after `max_standby_streaming_delay`, 30 seconds by default). Set
`hot_standby_feedback: "on"` on the replica (CloudNativePG: `spec.postgresql.parameters`), or raise
`max_standby_streaming_delay` above the role's `statement_timeout`. Pack the assets with the
replica's host in `--database-uri`.

**Results cache.** Superset 6.1 caches no chart data by default (`DATA_CACHE_CONFIG` is
`NullCache`): every dashboard view runs every chart query again. Give it a Redis cache, for example
`DATA_CACHE_CONFIG = {"CACHE_TYPE": "RedisCache", "CACHE_DEFAULT_TIMEOUT": 600, "CACHE_KEY_PREFIX":
"superset_data_", "CACHE_REDIS_URL": "redis://<host>:6379/1"}`. The monthly sums change with every
call, so a timeout of minutes shows new calls late by at most that much; `cache_timeout` on the
dataset or a chart overrides it for them.

**Row limits.** A chart returns at most `ROW_LIMIT` rows (50,000 by default) and SQL Lab at most
`SQL_MAX_ROW` (100,000); a chart's own `row_limit` is lower (100 to 10,000 in the shipped charts),
and a native filter loads at most `NATIVE_FILTER_DEFAULT_ROW_LIMIT` values (1,000); with 10,000 cost
centres the shipped cost centre filter therefore searches all values as you type (`searchAllOptions:
true`, "Dynamically search all filter values" in the filter's settings), and so does the filter Key
metadata. A row limit bounds what
Superset receives, not what Postgres reads: the role's `statement_timeout` is what stops a query
that reads too much. SQL Lab's own timeout (`SQLLAB_TIMEOUT`, 30 seconds) and the web server's
(`SUPERSET_WEBSERVER_TIMEOUT`, 60 seconds) cut the request, not the query; keep `statement_timeout`
at or below the latter. The connection carries `expose_in_sqllab: true`; turn it off in the asset
when people with SQL Lab rights should not run their own queries.

**Connections.** Superset 6.1 opens a new connection for every query on an analytics database
(`NullPool` in `superset/models/core.py`), so the role's connection limit is the cap on queries that
run at once; a dashboard with five charts runs five.

## Caveats

- The Superset Kubernetes Operator is at `v1alpha1`; its maintainers say that CRD schemas and
  behaviour may change.
- The `-dev` image is large: about 1.45 GB compressed for amd64 and arm64 together, 2.6 GB unpacked
  on arm64. It is the official image that carries a Postgres driver and Authlib; for production,
  an image of the lean variant with only those added is smaller.
- The dashboard reads `usage_monthly`, the dataset `focus_v1_5` the FOCUS 1.5 view. A future FOCUS
  version comes as a new view with a dataset of its own; `focus_v1_5` stays until the next major
  release of the portal ([compatibility.md](compatibility.md#focus-export)).
- The assets carry no cache settings; Superset caches query results as configured in its
  `DATA_CACHE_CONFIG`, so new calls may show up only after that timeout.

# FOCUS dashboards in Apache Superset

The FOCUS rows of Portal for agentgateway can be read by any SQL tool through the views
`focus_v1_5` and `focus_v1_4`. For Apache Superset this repository carries a dashboard as code: the
database connection, a dataset on `focus_v1_5`, five charts and the dashboard `FOCUS costs`, in the
format of Superset's asset import. The decision and its alternatives are in
[ADR-002](decisions/ADR-002-focus-dashboards-for-superset-as-code.md).

What the repository ships is the assets under `superset/assets`, the role's SQL
`superset/focus-reader.sql` and this page. Superset itself, the Superset Kubernetes Operator and
the Bun image of the import Job appear only in the kind test (`mise run test:kind -- --superset`)
and the demo (`mise run demo -- --superset`, see the README's "Try it locally");
installing Superset is the job of whoever runs the platform, and this page assumes one that runs.

Tested with Superset 6.1.0 (`apache/superset:6.1.0-dev`) on the Superset Kubernetes Operator 0.4.0
and PostgreSQL 19 ([supported-versions.md](supported-versions.md)).

## What the dashboard shows

| Chart | Type | Reads |
|---|---|---|
| Cost per month | bar chart | `SUM("BilledCost")` per calendar month of `ChargePeriodStart` (UTC) |
| Cost per cost centre | donut | the same per tag `agentgateway/cost_center`; calls without one form an empty slice |
| Cost per model | table | cost and tokens per `ResourceName`, the model name the caller asked for |
| Cost per key | table | cost and tokens per virtual key: tag `agentgateway/caller` of the rows whose `agentgateway/caller_kind` is `virtual_key` |
| Calls without a price | table | tokens and cost per caller and model of the rows tagged `agentgateway/unpriced`: daily sums with at least one call to a model without a price, which the journal records at 0 |

The dashboard filters by charge period and cost centre. The dataset offers the metrics `cost`
(`SUM("BilledCost")`) and `tokens` (`SUM("ConsumedQuantity")`), every column of the view, and the
calculated columns `caller`, `caller_kind`, `cost_center`, `client`, `unpriced`, `model_id` and
`token_direction` from `Tags` and `SkuPriceDetails`, for charts of your own.

## 1. A role that reads only the views

[`superset/focus-reader.sql`](../superset/focus-reader.sql) creates the login role `focus_reader`,
or updates it when it exists, and grants it `SELECT` on `focus_v1_5` and `focus_v1_4` and `USAGE` on
their schema; nothing else. The views run with the rights of their owner, the portal's login, so the
role reads the FOCUS rows without any right on the journal's tables. Its transactions are read-only
by default (`default_transaction_read_only`); the grants, not that setting, are what keeps it from
writing.

Run it in the portal's database as a role that may create roles and owns the views (or grant the
views as their owner in a second step):

```bash
psql "postgres://<admin>@<host>:5432/<portal database>" \
  --set password='<a new password>' --file superset/focus-reader.sql
```

`--set schema=<schema>` grants a schema other than `public`, for a portal whose login has another
schema first in its `search_path`; set the same `schema` in
`superset/assets/datasets/agentgateway-portal/focus_v1_5.yaml`. The password goes to the server as
part of an `ALTER ROLE` statement; use `\password focus_reader` in `psql` instead where statements
are logged.

The views take `BillingCurrency`, `BillingAccountId`, `BillingAccountName` and the provider names
from session settings that the portal sets for its export. A query by any other client sees the
defaults (`EUR`, `agentgateway`). When the portal's `focus.*` values differ, set them on the role:

```sql
ALTER ROLE focus_reader SET agentgateway_portal.billing_currency = 'USD';
ALTER ROLE focus_reader SET agentgateway_portal.billing_account_id = '<focus.billingAccountId>';
ALTER ROLE focus_reader SET agentgateway_portal.billing_account_name = '<focus.billingAccountName>';
ALTER ROLE focus_reader SET agentgateway_portal.provider_name = '<focus.providerName>';
```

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

[`hack/superset-import.ts`](../hack/superset-import.ts) does the same with the passwords read from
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

## Caveats

- The Superset Kubernetes Operator is at `v1alpha1`; its maintainers say that CRD schemas and
  behaviour may change.
- The `-dev` image is large: about 1.45 GB compressed for amd64 and arm64 together, 2.6 GB unpacked
  on arm64. It is the official image that carries a Postgres driver and Authlib; for production,
  an image of the lean variant with only those added is smaller.
- The dashboard reads `focus_v1_5`. A future FOCUS version comes as a new view with a dataset of its
  own; `focus_v1_5` stays until the next major release of the portal
  ([compatibility.md](compatibility.md#focus-export)).
- The assets carry no cache settings; Superset caches query results as configured in its
  `DATA_CACHE_CONFIG`, so new calls may show up only after that timeout.

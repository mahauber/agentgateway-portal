# Environment variables

The binary reads its settings from environment variables and its secrets from the files that
`DATABASE_URL_FILE` and `OIDC_CLIENT_SECRET_FILE` name; it reports every problem at once and
exits. The chart sets every variable from its values, each described in
[values.schema.json](https://github.com/mahauber/agentgateway-portal/blob/main/charts/agentgateway-portal/values.schema.json).

| Variable | Chart value | Default | Meaning |
|---|---|---|---|
| `PORTAL_URL` | `publicURL` | required | origin under which browsers reach the portal; writes must come from it |
| `CURRENCY` | `currency` | `USD` | ISO 4217 code, in capital letters, of the currency of every gateway's price catalog: costs, budgets, alerts and `BillingCurrency` of the export are in it, nothing is converted ([currency](gateway.md#currency)); `FOCUS_BILLING_CURRENCY`, its name before, is refused |
| `DATABASE_URL_FILE` | `database.existingSecret`, `database.key` | required | file with the Postgres connection string |
| `DATABASE_MIGRATION_TIMEOUT` | `database.migrationTimeout` | `1h` | longest time the migrations at start may take, at least `1m`; waiting for another replica's migration counts against it |
| `OIDC_ISSUER` | `oidc.issuer` | required | issuer URL of the identity provider |
| `OIDC_CLIENT_ID` | `oidc.clientId` | required | client id of the portal |
| `OIDC_CLIENT_SECRET_FILE` | `oidc.existingSecret`, `oidc.key` | required | file with the client secret |
| `OIDC_REDIRECT_URL` | `oidc.redirectURL` | `PORTAL_URL` + `/auth/callback` | redirect URL registered at the provider |
| `OIDC_SCOPES` | `oidc.scopes` | `openid profile email` | scopes of the sign-in; must contain `openid` |
| `OIDC_ADMIN_CLAIM` | `oidc.adminClaim` | required (chart: `realm_access.roles`) | dotted path into the claims whose string or list must hold the admin value |
| `OIDC_ADMIN_VALUE` | `oidc.adminValue` | required (chart: `platform-admin`) | value that makes an admin |
| `OIDC_READER_VALUE` | `oidc.roles.reader.value` | empty, nobody holds the role | value that makes a reader, who reads everything an admin reads and writes nothing ([roles](install.md#roles)); matched exactly, as the admin value is |
| `OIDC_READER_CLAIM` | `oidc.roles.reader.claim` | `OIDC_ADMIN_CLAIM` | dotted path into the claims whose string or list must hold the reader value; refused without that value |
| `OIDC_COST_READER_VALUE` | `oidc.roles.costReader.value` | empty, nobody holds the role | value that makes a cost reader, who reads cost data, the FOCUS export and budgets ([roles](install.md#roles)); matched exactly |
| `OIDC_COST_READER_CLAIM` | `oidc.roles.costReader.claim` | `OIDC_ADMIN_CLAIM` | dotted path into the claims whose string or list must hold the cost reader value; refused without that value |
| `OIDC_NAME_CLAIM` | `oidc.nameClaim` | `preferred_username` | claim recorded as the actor; the subject when missing |
| `OIDC_EMAIL_VERIFIED_CLAIM` | `oidc.emailVerifiedClaim` | `email_verified` | dotted path into the claims that must be `true` or `"true"` for the `email` claim to name the person; `xms_edov` for Entra ID |
| `OIDC_TRUST_UNVERIFIED_EMAIL` | `oidc.trustUnverifiedEmail` | `false` | `true` takes the `email` claim also when `OIDC_EMAIL_VERIFIED_CLAIM` is missing (AD FS); `false` in that claim still drops it. With `true` the portal binds no key owner to a sign-in ([ADR-019](decisions/ADR-019-bind-person-owners-to-their-sign-in.md)): owners of the kind `person` keep matching by e-mail address |
| `OIDC_GROUPS_CLAIM` | `oidc.groupsClaim` | `groups` | dotted path into the claims whose string or list names the person's groups; a key whose owner is a group with exactly one of these values, case and every `/` included, shows on the person's page My usage |
| `OIDC_PERSON_CLAIM` | `people.idClaim` | `sub` | dotted path into the ID token's claims whose string names the person as the journal records the person's calls; My usage and the person's own budgets and requests use it. Entra ID: `oid`, with the access log attribute `portal.person` that the chart adds for any claim but `sub` ([gateway.md](gateway.md#person-attribute)). A sign-in without the claim works; My usage then says the person id is missing |
| `OIDC_BEARER_AUDIENCE` | `oidc.bearerAudience` | empty, refuses bearer tokens | audience of bearer tokens, accepted on GET and HEAD |
| `SESSION_MAX_AGE` | `sessionMaxAge` | `10h` | longest session; it also ends with the provider's session |
| `SESSION_COOKIE_SECURE` | none | `true` when `PORTAL_URL` is https | `Secure` on the cookies |
| `HSTS_MAX_AGE` | `hstsMaxAge` | `8760h` when `PORTAL_URL` is https, else none | `Strict-Transport-Security` max-age as a duration, without `includeSubDomains` or `preload`; `0s` sends none |
| `KEYS_NAMESPACE` | `keys.namespace` | required (chart: release namespace) | namespace of the key Secrets, revisions and the leader Lease |
| `KEYS_SELECTOR` | `keys.selector` | `agentgateway-portal.dev/key=true` | label the policy's `secretSelector` matches |
| `KEYS_MAX_LIFETIME` | `keys.maxLifetime` | `8760h` | latest expiry of a key from now for new keys and edits of the expiry, at least `24h`; keys that expire later are listed in the key list's attention box |
| `KEYS_DEFAULT_MONTHLY_BUDGET` | `keys.defaultMonthlyBudget` | `500` | monthly budget in `CURRENCY` that the new-key dialog suggests |
| `KEYS_MAX_MONTHLY_BUDGET` | `keys.maxMonthlyBudget` | none, no upper limit | highest monthly budget of a key in `CURRENCY` |
| `KEYS_ROTATION_OVERLAP_DAYS` | `keys.rotationOverlapDays` | `0,1,7,14` | days the old key keeps working after a rotation |
| `KEYS_ROTATION_INTERVAL_DAYS` | `keys.rotationIntervalDays` | `30,90,180`, those within `KEYS_MAX_LIFETIME` | rotation intervals in days a key may choose, each at most `KEYS_MAX_LIFETIME`; once its current generation is that old, the key is marked "rotation due" |
| `KEYS_REMOVE_AFTER` | `keys.removeAfter` | `720h` | how long after its expiry a key generation is deleted |
| `AUDIT_RETENTION_MONTHS` | `keys.auditRetentionMonths` | `13` | months the audit log is kept: key revisions, budget audit rows, budget requests, raises and the records of person exports and ended erasures. The newest revision of each key name and its newest successful one stay, without the people in them once the key has no Secret; the current month and the newest row of each budget amount in force stay ([design](design.md#background-loop), [budgets](budgets.md#retention)) |
| `BUDGET_UNITS_PER_CURRENCY_UNIT` | `keys.unitsPerCurrencyUnit` | `100000` | budget units per unit of `CURRENCY` in the key metadata and the rate limit cost; `BUDGET_UNITS_PER_EURO`, its name before, is refused |
| `GATEWAY_POLICY_NAME` | `gateway.policyName` | required (chart: `agentgateway-portal-keys`) | AgentgatewayPolicy with `apiKeyAuthentication` in the keys namespace |
| `GATEWAY_POLICY_NAMESPACE` | none | `KEYS_NAMESPACE` | must equal `KEYS_NAMESPACE` |
| `GATEWAY_NAMESPACE` | `gateway.namespace` | required | namespace of the Gateway |
| `GATEWAY_NAME` | `gateway.name` | required | name of the Gateway |
| `GATEWAY_LISTENER` | `gateway.listener` | empty, the whole Gateway | listener (`sectionName`) whose models are offered |
| `GATEWAY_MODEL_NAMESPACE` | `gateway.modelNamespace` | empty, every namespace | namespace of the AgentgatewayModels offered to keys |
| `GATEWAY_BASE_URL` | `gateway.baseURL` | none | public OpenAI base URL of the gateway, shown with a new key |
| `GATEWAY_DISPLAY_NAME` | `gateway.displayName` | `default` | name of the default gateway in the UI's gateway switch and in `SubAccountName` of the FOCUS 1.5 export; at most 255 bytes of UTF-8 without NUL |
| `GATEWAYS_FILE` | `gateways` | none, the default gateway only | JSON list of the further gateways, which the chart writes from `gateways` into a ConfigMap mounted at `/etc/agentgateway-portal/gateway-list/gateways.json`; each with `name` (1 to 32 characters of a-z, 0-9 and `-`, not `default`), `keysNamespace`, `gatewayNamespace`, `gatewayName` and optionally `displayName` (default its name, at most 255 bytes), `policyName` (default `GATEWAY_POLICY_NAME`), `listener`, `modelNamespace`, `baseURL` and `kubeconfig`, the absolute path of a kubeconfig file of another cluster (the chart mounts `kubeconfigSecret` at `/etc/agentgateway-portal/gateways/<name>/<key>`); unknown fields are refused ([docs/remote-gateways.md](remote-gateways.md)) |
| `JOURNAL_EVENT_RETENTION_MONTHS` | `journal.eventRetentionMonths` | `1` | calendar months (UTC) of single calls kept before the current one; at 1 the current and the previous month ([design](design.md#journal-and-focus)) |
| `JOURNAL_DAILY_RETENTION_MONTHS` | `journal.dailyRetentionMonths` | `13` | months the daily sums are kept |
| `OTLP_MAX_BODY_MIB` | `journal.intake.maxBodyMiB` | `4` | largest body of one OTLP request in MiB, compressed and decoded; larger ones get 413 |
| `OTLP_MAX_RECORDS` | `journal.intake.maxRecords` | `2048` | most log records in one OTLP request, with at most 128 protobuf messages per record; more get 413 |
| `OTLP_MAX_CONCURRENT_REQUESTS` | `journal.intake.maxConcurrentRequests` | `4` | OTLP requests handled at once per pod; more get 503, which the sender retries |
| `OTLP_AUTH_ENABLED` | `journal.intake.auth.enabled` | `false` | refuse OTLP requests without a known credential (401) and calls of a gateway the credential may not write for; needs `OTLP_TOKEN_HASHES_DIR` or `OTLP_COLLECTORS_FILE` ([Sender credentials](gateway.md#sender-credentials)) |
| `OTLP_TOKEN_HASHES_DIR` | `journal.intake.auth.tokenHashesSecret` (mounted) | | folder with one file per gateway, named after it, each line the SHA-256 of one token in lowercase hex; read again every ten seconds |
| `OTLP_COLLECTORS_FILE` | `journal.intake.auth.collectors` (rendered) | | JSON list of Collectors (`name`, `cluster`, `namespace`, `serviceAccount`, `gateways`) whose ServiceAccount tokens the portal checks with a TokenReview |
| `OTLP_TOKEN_AUDIENCE` | `journal.intake.auth.tokenAudience` | `agentgateway-portal` | audience the Collectors' tokens must carry, of this installation's own; refused when it is an in-cluster name of the Kubernetes API server or, at start, the service account issuer of a cluster a Collector names |
| `FOCUS_BILLING_ACCOUNT_ID` | `focus.billingAccountId` | `agentgateway` | `BillingAccountId`; at most 255 bytes of UTF-8 without NUL |
| `FOCUS_BILLING_ACCOUNT_NAME` | `focus.billingAccountName` | `agentgateway` | `BillingAccountName`; at most 255 bytes of UTF-8 without NUL |
| `FOCUS_PROVIDER_NAME` | `focus.providerName` | `agentgateway` | provider and invoice issuer names; at most 255 bytes of UTF-8 without NUL |
| `FOCUS_MAX_RANGE_DAYS` | `focus.maxRangeDays` | `92` | longest range of days of one export |
| `FOCUS_MAX_CONCURRENT_EXPORTS` | `focus.maxConcurrentExports` | `2` | exports running at once per pod, not counting previews; more get 429; keep it below the database pool size |
| `BUDGETS_FILE` | `budgets`, `gateways[].budgets` | none, no budgets beyond keys | JSON list of the budget settings of the gateways in the portal's own cluster whose budgets the portal controls ([docs/budgets.md](budgets.md)), with the channel and thresholds of each budget's alerts ([docs/alerts.md](alerts.md#budgets-beyond-keys)) |
| `LEADER_ELECTION_ID` | `leaderElectionId` | `agentgateway-portal` | name of the Lease in the keys namespace |
| `LISTEN_ADDR` | `service.httpPort` | `:8080` | UI, API and sign-in |
| `OTLP_LISTEN_ADDR` | `service.otlpPort` | `:4318` | OTLP/HTTP `/v1/logs` |
| `METRICS_LISTEN_ADDR` | `service.metricsPort` | `:9090` | `/metrics`, `/healthz`, `/readyz` |
| `LOG_FORMAT` | `logFormat` | `json` | `json` or `text` |

The FOCUS export takes `version=1.5` (the default) or `version=1.4`. Bearer tokens read it like
this, with `$TOKEN` an access token of the audience `oidc.bearerAudience` whose claims hold the
value of the cost reader, reader or admin role:

```bash
curl -H "Authorization: Bearer $TOKEN" -o focus.parquet \
  "https://portal.example.org/api/v1/focus?from=2026-11-01&to=2026-11-30&format=parquet"
```

[focus-export.md](focus-export.md) has a CronJob that does this every night and uploads the files to
object storage.

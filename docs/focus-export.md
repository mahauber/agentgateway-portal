# FOCUS export to object storage

The portal streams the FOCUS data on request, it does not push it anywhere. To get it into a bucket
every night, run the Kubernetes CronJob of
[`focus-export/`](https://github.com/mahauber/agentgateway-portal/tree/main/focus-export): it fetches
the running and the previous month from `GET /api/v1/focus` with [curl](https://curl.se) and uploads
them with [rclone](https://rclone.org) to Amazon S3, other S3 storage, Google Cloud Storage or Azure
Blob Storage. The decision and its alternatives are in
[ADR-025](decisions/ADR-025-focus-export-to-object-storage-with-a-cronjob.md), RFC
[#239](https://github.com/mahauber/agentgateway-portal/issues/239) and issue
[#98](https://github.com/mahauber/agentgateway-portal/issues/98).

The folder is an example to copy and adjust, not part of the chart and not a contract
([compatibility.md](compatibility.md#not-covered)). A copy does not update itself:
[CHANGELOG.md](../CHANGELOG.md) names the changes, the two images included.

It needs:

- a release of the portal with the role cost reader ([Roles](install.md#roles)),
- an identity provider that gives a client a token of its own (the grant `client_credentials`),
- a bucket, and an identity or a key that may write to it.

| File | Content |
|---|---|
| `cronjob.yaml` | the CronJob: `download` (curl) as init container, then `upload` (rclone) |
| `download.sh`, `upload.sh` | their scripts, POSIX shell |
| `serviceaccount.yaml` | the ServiceAccount that carries the cloud identity |
| `networkpolicy.yaml` | egress to the cluster DNS and to port 443, no ingress |
| `kustomization.yaml` | the files above and the ConfigMap with the scripts |
| `prometheusrule.yaml` | two alerts, for clusters with the Prometheus Operator |

## What it stores

```text
<bucket>/<prefix>/focus-1.5/billing_period=2026-12/focus.parquet
<bucket>/<prefix>/focus-1.5/billing_period=2026-12/manifest.json
```

```json
{"file":"focus.parquet","focus_version":"1.5","bytes":21488890,"sha256":"b70f…","created":"2026-12-22T03:00:41Z"}
```

- **One file per calendar month (UTC), replaced by every run.** A run writes the month of yesterday
  and the one before. The journal takes a call until the end of the month after it, so a file per day
  would miss late calls.
- **A month is final** with the first run of the month after next: the run on 1 March writes January
  for the last time.
- **The manifest comes last.** A reader that must be certain compares `sha256` with the file and
  tries again on a mismatch, which means that a run is replacing the file. Each store replaces an object in
  one step, so nobody reads half a file.
- **A broken download never replaces a file.** The upload starts only after every month was fetched
  whole. An answer that is not a FOCUS file, such as a sign-in page or a redirect, fails the run.
- **All gateways are in one file**, told apart by `SubAccountId`.
- The manifest has no row count. The Parquet footer has it, and `rows` of
  `GET /api/v1/costs/summary`.

## 1. A client for the portal

Set `oidc.bearerAudience` and a value for the role cost reader in the portal's values
([Roles](install.md#roles)):

```yaml
oidc:
  bearerAudience: agentgateway-portal-api
  roles:
    costReader:
      value: portal-cost-reader
```

Create a client of its own for the job at the identity provider. Its access token must be a JWT that
carries the audience `oidc.bearerAudience`, not the portal's client ID, and the value of the
cost reader, no other role's. With it the job reads costs, the FOCUS export and budgets, but no keys,
single calls or audit log, and changes nothing.

- **Keycloak**: a client with client authentication and service account roles; the realm role
  `portal-cost-reader` assigned to its service account; an audience mapper that adds
  `agentgateway-portal-api` to the access token. `TOKEN_URL` is
  `https://<host>/realms/<realm>/protocol/openid-connect/token`, `SCOPE` stays empty.
- **Entra ID**: an app registration for the job with the app role of the type Applications, as
  [Roles](install.md#roles) describes under "Tools with Entra ID". `TOKEN_URL` is
  `https://login.microsoftonline.com/<tenant>/oauth2/v2.0/token`, `SCOPE` is
  `api://<client ID of the API's app registration>/.default`.

`download.sh` sends the client ID and secret in the body of the token request
(`client_secret_post`). For a provider that admits only HTTP Basic, or that wants a further
parameter, change that request in your copy.

## 2. Install

Copy the folder `focus-export/` of the release you run and set in `cronjob.yaml`:

| Variable | Container | Value |
|---|---|---|
| `PORTAL` | download | the portal's public HTTPS address without a slash at the end |
| `TOKEN_URL` | download | the provider's token endpoint |
| `CLIENT_ID`, `SCOPE` | download | the job's client; the scope only where the provider asks for one |
| `FORMAT` | download | `parquet` or `csv` |
| `FOCUS_VERSION` | download | `1.5` or `1.4`; change the path in `DEST` with it |
| `MONTHS_BACK` | download | months before the newest one; `1` for the nightly run |
| `DEST` | upload | `store:<bucket>/<prefix>/focus-1.5/`; keep the slash at the end |
| `RCLONE_CONFIG_STORE_…` | upload | the store, see [the next section](#3-the-store) |

The file `client-secret` holds the client's secret:

```bash
kubectl create namespace focus-export
kubectl label namespace focus-export pod-security.kubernetes.io/enforce=restricted
kubectl create secret generic focus-export --namespace focus-export --from-file=client-secret
kubectl apply --namespace focus-export --kustomize focus-export
```

Then run it once and read its log:

```bash
kubectl create job focus-export-first --namespace focus-export --from=cronjob/focus-export
kubectl wait --namespace focus-export --for=condition=Complete job/focus-export-first --timeout=15m
kubectl logs --namespace focus-export job/focus-export-first --container download
kubectl logs --namespace focus-export job/focus-export-first --container upload
```

Parquet carries types and unchanged texts. The CSV puts a `'` before a text that starts like a
formula. After a change of `FORMAT` the file of the other format stays in the bucket; the manifest
names the current one.

For a file of one gateway or one kind of caller, append a filter such as `&gateway=<name>` or
`&caller_kind=virtual_key` to the address in `download.sh` and give that copy a `DEST` of its own.

The job waits when the portal answers `429`, up to five times, and Kubernetes starts a failed Job's
pod again up to three times. Both months are on the node's disk until the upload is done (`work`, 12 GiB).
[scale.md](scale.md) has the size of a month at 100,000 people.

## 3. The store

Create the bucket first; the job does not. Only `upload` reads these variables. rclone takes every
option of a store as `RCLONE_CONFIG_STORE_<OPTION>`.

The identity needs to list, write and **read** below the prefix: rclone asks for each object's size and
checksum after the upload. It never deletes, but Google counts replacing an object as deleting it.
CI tests the job against `rclone serve s3`; Amazon, Google and Azure were not tried with a real
account.

### Amazon S3

The CronJob as it is, with your region. **Set `RCLONE_CONFIG_STORE_REGION`**: without it rclone takes
`us-east-1`, whatever `AWS_REGION` in the pod says.

| Identity | What to do |
|---|---|
| IAM role for the ServiceAccount (IRSA) | annotate `serviceaccount.yaml` with `eks.amazonaws.com/role-arn` |
| EKS Pod Identity | associate the ServiceAccount; allow egress to `169.254.170.23/32` on port 80 |
| Access key | as for [other S3 storage](#other-s3-storage) |

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": "s3:ListBucket",
      "Resource": "arn:aws:s3:::finops",
      "Condition": {"StringLike": {"s3:prefix": "agentgateway/focus-1.5/*"}}
    },
    {
      "Effect": "Allow",
      "Action": ["s3:PutObject", "s3:GetObject", "s3:AbortMultipartUpload"],
      "Resource": "arn:aws:s3:::finops/agentgateway/focus-1.5/*"
    }
  ]
}
```

### Other S3 storage

```yaml
- {name: RCLONE_CONFIG_STORE_TYPE, value: s3}
- {name: RCLONE_CONFIG_STORE_PROVIDER, value: Other}
- {name: RCLONE_CONFIG_STORE_ENDPOINT, value: https://s3.example.org}
- {name: RCLONE_CONFIG_STORE_NO_CHECK_BUCKET, value: "true"}
- name: RCLONE_CONFIG_STORE_ACCESS_KEY_ID
  valueFrom: {secretKeyRef: {name: focus-export-store, key: access-key-id}}
- name: RCLONE_CONFIG_STORE_SECRET_ACCESS_KEY
  valueFrom: {secretKeyRef: {name: focus-export-store, key: secret-access-key}}
```

[rclone's page](https://rclone.org/s3/) lists the providers it knows by name, such as `Ceph`. Remove
`RCLONE_CONFIG_STORE_ENV_AUTH`.

### Google Cloud Storage

```yaml
- {name: RCLONE_CONFIG_STORE_TYPE, value: google cloud storage}
- {name: RCLONE_CONFIG_STORE_ENV_AUTH, value: "true"}
- {name: RCLONE_CONFIG_STORE_BUCKET_POLICY_ONLY, value: "true"}
- {name: RCLONE_CONFIG_STORE_NO_CHECK_BUCKET, value: "true"}
```

- `BUCKET_POLICY_ONLY` is for a bucket with uniform bucket-level access.
- rclone uses Application Default Credentials, which on GKE with Workload Identity Federation come
  from the metadata server. Give the ServiceAccount's principal access to the bucket.
- Replacing an object needs `storage.objects.delete` besides `create`, `get` and `list`
  ([Google's reference](https://docs.cloud.google.com/storage/docs/json_api/v1/objects/insert)), so
  `roles/storage.objectCreator` works on the first night only. `roles/storage.objectUser` has all
  four. Because the identity can delete, give it a bucket of its own.
- Allow egress to the metadata server: `169.254.169.252/32` on ports 987 and 988, with Dataplane V2
  `169.254.169.254/32` on ports 80 and 8080
  ([Google's page](https://docs.cloud.google.com/kubernetes-engine/docs/how-to/network-policy)).

### Azure Blob Storage

```yaml
- {name: RCLONE_CONFIG_STORE_TYPE, value: azureblob}
- {name: RCLONE_CONFIG_STORE_ACCOUNT, value: examplefinops}
- {name: RCLONE_CONFIG_STORE_ENV_AUTH, value: "true"}
- {name: RCLONE_CONFIG_STORE_NO_CHECK_CONTAINER, value: "true"}
```

- `DEST` is `store:<container>/<prefix>/focus-1.5/`.
- With Microsoft Entra Workload ID, annotate `serviceaccount.yaml` with
  `azure.workload.identity/client-id` and label the pod template with
  `azure.workload.identity/use: "true"`.
- The built-in role is Storage Blob Data Contributor on the container. It includes deleting; a custom
  role with the data actions `…/blobs/read`, `…/blobs/write` and `…/blobs/add/action` does not.

## Network

`networkpolicy.yaml` admits DNS to `kube-system` and port 443 to any address, because a NetworkPolicy
knows no host names. Narrow it to your addresses where they are fixed, and add the metadata
addresses named above.

Use the portal's public HTTPS address: its Service speaks plain HTTP, so the token would cross the
cluster network unencrypted. A job that calls the Service nevertheless needs an egress rule for the
portal's pods on port 8080 and, where `networkPolicy.ingress.http` names peers, an entry there.

The portal's own NetworkPolicy needs no new egress. For a private certificate authority, mount its
certificate and set `CURL_CA_BUNDLE` in `download` and `RCLONE_CA_CERT` in `upload`.

## First fill and repair

A nightly run needs no care after an outage: the next one brings both months up to date. Fill more
months by hand

- for the first fill,
- when no run succeeded across the first day of a month (`MONTHS_BACK=2`),
- after past months changed in the journal.

```bash
kubectl create job focus-export-repair --namespace focus-export --from=cronjob/focus-export \
  --dry-run=client --output=json |
  kubectl set env --local --filename=- --containers=download --output=json MONTHS_BACK=12 |
  kubectl create --filename=-
```

**Never go above 12.** The portal deletes daily sums older than 13 months day by day
(`journal.dailyRetentionMonths`), so a month further back is already cut, and the run would replace its
complete file. With a shorter retention the limit is one month less than it. With a portal up to
0.4.1 the limit is 11 on 30 and 31 March and 1 April: it has then deleted the first days of March of
the year before too early.

Such a run holds all its months on the node's disk before it uploads them; raise the `sizeLimit` of
`work` for a large installation.

## Is it running

- `kubectl get cronjob focus-export --namespace focus-export` shows the last schedule, and
  `.status.lastSuccessfulTime` the last success, a Job started by hand included. Kubernetes reports such
  a Job with the event `UnexpectedJob`; that is no error.
- `created` in the manifest is the time of the download.
- `prometheusrule.yaml` has two alerts on the metrics of
  [kube-state-metrics](https://github.com/kubernetes/kube-state-metrics): `FocusExportFailed` while a
  Job failed and none has succeeded since, and `FocusExportOverdue` after 36 hours without a success,
  which also catches a CronJob that never starts one. Add the file to `resources` in
  `kustomization.yaml`. Both count Jobs whose name starts with `focus-export-`, those started by hand too.

The portal's pages and alert channels do not know about the job.

| In the log | Reason |
|---|---|
| `gave no token` | the provider refused the client or the scope, or cannot be reached; curl's line above says which |
| `gave no FOCUS file`, after `error: 401` | the portal does not accept the token: its issuer, audience or signature, or `oidc.bearerAudience` is not set |
| `gave no FOCUS file`, after `error: 403` | the token does not carry the cost reader's value |
| `gave no FOCUS file`, after `curl: (18)` | the export was cut short, for example by a portal pod that stopped; the next try starts anew |
| `answered '302 …'` or `'200 text/html'` | `PORTAL` is not the portal's address, or a proxy before it asks for a sign-in |
| `is a file not a directory` | the store refused access, and `DEST` lacks its slash at the end |

## Personal data

A FOCUS row holds one caller's use of one model on one day. For people that is their id in
`PrincipalId` and the tag `agentgateway/caller`, the cost centre, the client, tokens and cost. There are
no display names, but the id is the claim of `people.idClaim`, which a directory resolves to a person.
Names and metadata of keys can name a team or a person too.

So the bucket holds **personal data** in a copy the portal does not control:

- You decide who reads it and how long files and old object versions stay. The portal's retention does
  not apply there.
- [Erasing a person](personal-data.md#erase-a-person) in the portal does not reach the bucket. Once the
  erasure is `done`, a [run with `MONTHS_BACK=12`](#first-fill-and-repair) replaces the newest 13 months;
  older files, old versions and copies in a FinOps tool need handling of their own.
- For a bucket without people, export `caller_kind=virtual_key`, `machine` and `agent` to a `DEST`
  each. The cost of people is then missing from the sums.

## What FinOps tools take

The costs are estimates from the gateway's price catalog, not the provider's invoice: do not add them to
the provider's bill, or the same calls count twice
([gateway.md](gateway.md#estimates-not-the-invoice)).

Query engines read the Parquet files as they are; `billing_period` in the path is a Hive partition.
Tried with DuckDB 1.5 on copies of the files:

```sql
SELECT billing_period, sum(BilledCost)
FROM read_parquet('s3://finops/agentgateway/focus-1.5/*/focus.parquet', hive_partitioning = true)
GROUP BY billing_period;
```

Many hosted tools do not read FOCUS from a bucket (their pages, read on 2026-12-22):

| Tool | Takes | So |
|---|---|---|
| [Vantage](https://docs.vantage.sh/connecting_custom_providers) | CSV by upload or API, at most 10,000 rows and 5 MB a file | split the CSV and post it |
| [Datadog](https://docs.datadoghq.com/cloud_cost_management/setup/custom/) | CSV or JSON by upload or API, with the column `ProviderName`, in USD | add the column, which FOCUS 1.4 dropped |
| [CloudZero](https://docs.cloudzero.com/docs/anycost-cbf-drop-specs) | files in an S3 bucket in its Common Bill Format | convert |
| [Microsoft FinOps hubs](https://learn.microsoft.com/cloud-computing/finops/toolkit/hubs/data-processing) | Parquet in a folder layout of its own, then a `manifest.json` | change paths and manifest; it names FOCUS up to 1.2 |

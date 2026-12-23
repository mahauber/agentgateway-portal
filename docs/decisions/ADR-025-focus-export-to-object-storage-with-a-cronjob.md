# ADR-025: FOCUS export to object storage with a CronJob beside the portal

## Status

Accepted

## Date

2026-12-23

## Context

RFC [#239](https://github.com/mahauber/agentgateway-portal/issues/239), for issue
[#98](https://github.com/mahauber/agentgateway-portal/issues/98): FinOps tools and data lakes should
get the FOCUS data on a schedule instead of someone downloading it on the Cost data page. The route
`GET /api/v1/focus` already streams a month, breaks the connection when an export fails and answers
429 when it is busy, and the role cost reader
([ADR-024](ADR-024-read-only-roles-beside-admin.md)) lets a job read it without an admin's token.
What was missing is the schedule and the upload. The owner accepted the RFC on 2026-12-23.

## Decision

- **A documented and tested CronJob, no code in the portal.** `focus-export/` holds a CronJob that
  fetches the files with curl and uploads them with rclone, its ServiceAccount, NetworkPolicy and
  alert rules; [focus-export.md](../focus-export.md) says how to set it up per identity provider and
  store.
- **Outside the chart**, as an example to copy. It is not a contract of
  [compatibility.md](../compatibility.md).
- **One file per calendar month**, the running and the previous month replaced every night, under
  `focus-1.5/billing_period=<YYYY-MM>/`, instead of the file per day that #98 asks for.
- **Parquet by default, CSV as a setting**, and a `manifest.json` written last with size and SHA-256
  but without a row count.
- **The files keep the person ids**, as the export on the Cost data page does. The documentation says
  that the bucket holds personal data and that an erasure must cover it.
- **The job's token holds the cost reader's value only.**
- **The scripts exist once.** `download.sh` and `upload.sh` are files of `focus-export/` that
  `kustomization.yaml` puts into the ConfigMap; `test/focusexport` runs the same files on the dates that
  matter, and the kind test runs the CronJob through an overlay against `rclone serve s3`.
- **Two pins of the images, one source.** `test/versions` and `cronjob.yaml` name curl and rclone by
  tag and digest; a test fails when they differ, and Dependabot is set up to move both in one pull
  request.

## Rationale

A CronJob covers all three clouds and S3-compatible storage without adding a module, cloud
credentials or egress to the pod that holds the database URL and the rights on the keys. Kubernetes
brings the schedule, the retries and the state. It is the line of
[ADR-012](ADR-012-postgres-backups-are-the-operators-job.md): the portal knows neither the storage
target nor its retention. A script that the operator can change also fits the FinOps tools better, many
of which want another layout or format.

The journal accepts a call until the end of the month after it, so a daily file written once can stay
incomplete, while a month's file that is replaced cannot. The checksum proves that a file is whole; an
exact row count would need code in the portal.

## Alternatives considered

- **Built into the portal**, run by the leader, with state and alerts in the UI: the better product for
  an admin who never opens a terminal, but a second subsystem with contracts of its own, 1 MB (S3 only)
  to 32 MB (all three clouds) more binary and up to 64 more modules, and cloud write access in the portal's pod. It
  can still follow with the same files.
- **The CronJob in the chart**: its values, two foreign images and every store's settings would become
  contracts of the chart.
- **A subcommand of the binary** that reads Postgres: needs no token, but gives the job the database
  URL.
- **Reading the views with SQL** through the role `focus_reader`
  ([ADR-002](ADR-002-focus-dashboards-for-superset-as-code.md)): suits tools that speak SQL and have a
  path to the database.

## Consequences

- The operator owns one more object and two images. A fix reaches a copied folder only through the
  changelog.
- Without the grant `client_credentials` at the identity provider the job does not work.
- The portal's pages and alert channels do not show whether the export ran; `kubectl`, the manifest's
  time and two Prometheus rules do.
- The identity at the store must read as well as write, because rclone asks for the object after the
  upload, and at Google also delete, because replacing an object needs it there. The RFC expected
  write and list to be enough.
- A run reaches back 12 months at most, because the portal deletes daily sums after 13 months day by
  day; with a portal up to 0.4.1, 11 on 30 and 31 March and 1 April.
- The bucket is a copy of personal data outside the portal's retention. Re-pricing
  ([#94](https://github.com/mahauber/agentgateway-portal/issues/94)) and erasure
  ([#100](https://github.com/mahauber/agentgateway-portal/issues/100)) must tell the operator to run
  the repair.
- CI proves the job against `rclone serve s3` only. Amazon, Google and Azure need real accounts and
  stay untested.

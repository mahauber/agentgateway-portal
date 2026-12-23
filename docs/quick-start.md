# Quick start

You need:

- agentgateway 1.8 or later in Kubernetes mode, with its CRDs; the supported versions are in
  [supported-versions.md](supported-versions.md).
- PostgreSQL for the journal and the sessions (tested with 18 and 19), and a database the portal may
  create tables in; it migrates the schema at start.
- An OpenID Connect provider with a confidential client for the portal.
- For budgets and per-minute limits: a global rate limit service that the gateway calls.

Create the Secrets with the database URL and the client secret, write the values (see
[Install](install.md) for both), and install the chart:

```bash
helm install agentgateway-portal oci://ghcr.io/mahauber/charts/agentgateway-portal \
  --version 0.4.1 -n agentgateway-portal -f values.yaml
```

The chart's [README](../charts/agentgateway-portal/README.md) describes every value and has example
values for a listener of the portal's own and for the portal alone.

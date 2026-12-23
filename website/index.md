---
hide:
  - navigation
  - toc
---

<div class="hero" markdown>

# Virtual keys and FOCUS cost data for agentgateway

A web portal for the admins who run [agentgateway](https://agentgateway.dev)™ in Kubernetes
mode: issue and rotate virtual keys with budgets, follow every model call and its cost, and export
the costs as FOCUS. One Go binary with an embedded UI, installed with a Helm chart; it never sits
in the path of a model call.

[Get started](overview.md){ .md-button .md-button--primary }
[Install](docs/install.md){ .md-button }

</div>

![The key list of the portal: virtual keys with status, cost centre, models, budget used this month, expiry and last call](docs/images/keys.webp){ .screenshot }

## Install

=== "Helm"

    ```bash
    helm install agentgateway-portal oci://ghcr.io/mahauber/charts/agentgateway-portal \
      -n agentgateway-portal -f values.yaml
    ```

    The chart needs a Postgres database, an OpenID Connect client and agentgateway 1.8 or later
    in Kubernetes mode; [Install](docs/install.md) has the steps and the
    [Helm chart](charts/agentgateway-portal/README.md) every value.

=== "Demo on kind"

    ```bash
    git clone https://github.com/mahauber/agentgateway-portal.git
    cd agentgateway-portal
    mise trust && mise install
    mise run demo
    ```

    Needs mise and Docker. Brings up agentgateway, Postgres, a stub model upstream and the portal
    on a kind cluster of its own, with seeded keys and calls; [Try it locally](docs/try-locally.md)
    says how to sign in.

=== "Verify a release"

    ```bash
    IDENTITY=https://github.com/mahauber/agentgateway-portal/.github/workflows/release.yml@refs/heads/main
    ISSUER=https://token.actions.githubusercontent.com
    IMAGE=$(cat image-digest.txt)
    cosign verify --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER" "$IMAGE"
    ```

    `image-digest.txt` is an asset of each release; [Security and verification](SECURITY.md)
    covers the chart, the SBOMs and the checksums.

> [!NOTE]
> This site shows the documentation of `main`, which can describe changes that are not released
> yet; the [upgrade notes](CHANGELOG.md) say what each release contains. The documentation of a
> release is in the repository at its tag.

## What you can do

<div class="grid cards" markdown>

- :lucide-download: **[Install](docs/install.md)**

    ---

    The chart from GHCR, the database and OpenID Connect Secrets, and the gateway policy.

- :lucide-network: **[Configure the gateway](docs/gateway.md)**

    ---

    The access log attributes the journal reads, prices, and several gateways and clusters.

- :lucide-key-round: **[Keys](docs/design.md#key-storage)**

    ---

    Virtual keys as labelled Secrets the gateway reads: issue, rotate, revoke and expire them.

- :lucide-wallet: **[Budgets](docs/gateway.md#budget-modes)**

    ---

    Monthly budgets and per-minute limits per key, enforced by the gateway's rate limit service.

- :lucide-bell: **[Alerts](docs/alerts.md)**

    ---

    A signed webhook, Slack, Microsoft Teams or e-mail over SMTP hears when a key nears its budget,
    expiry or rotation.

- :lucide-chart-column: **[Usage](overview.md#what-it-does)**

    ---

    Every model call without its content, and usage by person, application, cost centre, key and model.

- :lucide-file-spreadsheet: **[FOCUS and Superset](docs/superset.md)**

    ---

    FOCUS 1.5 or 1.4 as CSV or Parquet, [every night to object storage](docs/focus-export.md), and a
    cost dashboard for Apache Superset as code.

- :lucide-layers: **[Several gateways](docs/remote-gateways.md)**

    ---

    One portal for the keys and costs of several gateways, in its own cluster or in others.

- :lucide-shield-check: **[Security](SECURITY.md)**

    ---

    Signed images and charts with SBOMs and provenance, and how to report a vulnerability.

</div>

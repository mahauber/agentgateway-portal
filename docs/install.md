# Install

Each release publishes the image `ghcr.io/mahauber/agentgateway-portal:<version>` (linux/amd64
and linux/arm64) and the chart `oci://ghcr.io/mahauber/charts/agentgateway-portal`, both signed
with cosign; [SECURITY.md](../SECURITY.md) says how to verify them. The chart runs the image of its
own version unless `image.tag` or `image.digest` says otherwise. [CHANGELOG.md](../CHANGELOG.md)
lists what each release changes.

To list the chart on Artifact Hub, add the Helm repository
`oci://ghcr.io/mahauber/charts/agentgateway-portal` in the Artifact Hub control panel and put the
repository ID it shows into `artifacthub-repo.yml`; the release workflow pushes that file to the
registry as the OCI artifact `ghcr.io/mahauber/charts/agentgateway-portal:artifacthub.io`.
Artifact Hub reads the `artifacthub.io/*` annotations of `Chart.yaml` (license, category, links,
image and changes) and the chart's README. It shows no cosign signature, as `artifacthub.io/signKey`
is for a PGP provenance key; verify the signature as [SECURITY.md](../SECURITY.md) says.

## Namespaces

The key Secrets, the AgentgatewayPolicy that reads them and the Gateway it targets share one
namespace: `secretSelector` reads Secrets of the policy's namespace only, and a policy targets a
Gateway of its own namespace. Set `keys.namespace` (empty takes the release namespace) and
`gateway.namespace` to that namespace. The portal itself may run in another namespace; the chart
gives it a Role in the keys namespace for the Secrets, the revision ConfigMaps and the leader
Lease, a ClusterRole that reads AgentgatewayModels, AgentgatewayPolicies and HTTPRoutes, and a
ValidatingAdmissionPolicy (`admissionPolicy.enabled`, Kubernetes 1.30 or later) that lets it write
only its own key Secrets and revisions. Anyone who can write Secrets in the keys namespace can
create keys the gateway accepts; keep that right to the portal and cluster admins. The portal's
`list` on Secrets reads every Secret of the keys namespace: no other credentials belong there. Keep
the Gateway's TLS certificate in another namespace and reference it through a ReferenceGrant (see
the chart's [README](../charts/agentgateway-portal/README.md#tls-certificates-in-another-namespace)).

## Steps

1. Create the database and, in the release namespace, a Secret with its connection string under
   the key `url`:

   ```bash
   kubectl create namespace agentgateway-portal
   kubectl create secret generic agentgateway-portal-database -n agentgateway-portal \
     --from-file=url=./database-url
   ```

2. Register the portal at the identity provider with the redirect URL
   `<publicURL>/auth/callback`, and put its client secret into a Secret under the key
   `client-secret`:

   ```bash
   kubectl create secret generic agentgateway-portal-oidc -n agentgateway-portal \
     --from-file=client-secret=./client-secret
   ```

   The admin claim (`oidc.adminClaim`, default `realm_access.roles`, with the value
   `oidc.adminValue`, default `platform-admin`) is read from the ID token at sign-in. Keycloak
   puts realm roles into the access token only; add a mapper that puts them into the ID token.
   People who only need to read get a role of their own instead ([Roles](#roles)).

   The e-mail address of a sign-in names the person for key owners of the kind `person`
   and becomes a new key's default owner only when the token says it is verified:
   `oidc.emailVerifiedClaim` (default `email_verified`) must be `true` or `"true"`. Keycloak sends
   `email_verified` (`true` once the address is verified or an admin marks it so). Entra ID sends
   no such claim: add the optional claim `xms_edov` (and `email`) to the app registration and set
   `oidc.emailVerifiedClaim: xms_edov`. AD FS sends none either: emit one with a claim rule, or,
   where only admins set the `mail` attribute, set `oidc.trustUnverifiedEmail: true`, which takes
   the address when the claim is missing. Without a verified address the person is known by
   subject and issuer.

   My usage finds a person's calls under the claim `people.idClaim` (default `sub`), which must
   name the person the same in the gateway's and the portal's tokens. Entra ID issues `sub` per
   app registration: when the gateway and the portal have registrations of their own, set
   `people.idClaim: oid` ([gateway.md](gateway.md#person-attribute)).

3. Write the values; the ones that matter:

   ```yaml
   publicURL: https://portal.example.org
   currency: USD
   database:
     existingSecret: agentgateway-portal-database
   oidc:
     issuer: https://id.example.org/realms/example
     clientId: agentgateway-portal
     existingSecret: agentgateway-portal-oidc
     bearerAudience: agentgateway-portal-api
   keys:
     namespace: ai-gateway
   gateway:
     namespace: ai-gateway
     name: agentgateway
     listener: direct
     baseURL: https://ai.example.org/v1
   networkPolicy:
     ingress:
       otlp:
         - namespaceSelector:
             matchLabels:
               kubernetes.io/metadata.name: ai-gateway
           podSelector:
             matchLabels:
               app.kubernetes.io/name: agentgateway
     egress:
       apiServer:
         cidrs: [10.0.0.1/32]
       postgres:
         to:
           - namespaceSelector:
               matchLabels:
                 kubernetes.io/metadata.name: postgres
       oidc:
         to:
           - ipBlock:
               cidr: 0.0.0.0/0
               except: [10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16]
   ```

   `networkPolicy.ingress.otlp` must name the gateway's proxy pods, or the collector that
   forwards their access log: with the list empty, no one reaches the OTLP port. The egress to the
   API server, Postgres and the identity provider has no default: name each with
   `networkPolicy.egress` (the API server by the addresses of `kubectl get endpointslices -n
   default -l kubernetes.io/service-name=kubernetes`), or the chart refuses to render. The
   example allows the identity provider on any public address; narrow it where its addresses are
   known.
   `oidc.bearerAudience` lets tools read the API, such as the FOCUS export, with a bearer token
   of that audience and a [role](#roles); leave it empty to refuse bearer tokens.
   `currency` is the currency of every gateway's price catalog, `USD` for agentgateway's built-in
   catalog; choose it once, since a later change relabels past months without converting them
   ([Currency](gateway.md#currency)).

4. Install the chart:

   ```bash
   helm install agentgateway-portal oci://ghcr.io/mahauber/charts/agentgateway-portal \
     --version 0.4.1 -n agentgateway-portal -f values.yaml
   ```

   To run an image you built yourself (`docker build -t <registry>/agentgateway-portal:<tag> .`),
   install the chart from this repository (`charts/agentgateway-portal`) instead and set
   `image.repository` and `image.tag`.

   The chart has no Ingress or HTTPRoute; publish the Service `agentgateway-portal` (the
   release name, port 8080) under `publicURL` with your own route. The portal refuses writes
   whose `Origin` is not exactly `publicURL`.

## Roles

Everyone who signs in has My usage: their own calls, budgets and keys. Beside it the portal knows
three roles, each given by a value in a claim of the token
([ADR-024](decisions/ADR-024-read-only-roles-beside-admin.md)):

| Role | May |
|---|---|
| admin | everything |
| reader | read everything an admin reads: keys with their owners, single calls, spend per person by name, budgets and requests, the audit log, alerts, costs, the list of erasures; change nothing |
| cost reader | read the cost summary, the FOCUS export and the budgets; the export names people by the id of `people.idClaim`, not by name |

```yaml
oidc:
  adminClaim: realm_access.roles
  adminValue: platform-admin
  roles:
    reader:
      value: portal-reader
    costReader:
      claim: groups
      value: portal-cost-reader
```

A role without a `value` is held by nobody, which is the default. `claim` is a dotted path and
defaults to `oidc.adminClaim`. The value matches exactly, case and every `/` included, a claim that is
a string or an entry of one that is a list. A person with several matching values holds all those
roles, so the same value for two roles gives both.

The browser shows a reader every page and a cost reader Budgets (the amounts, not the requests), Cost
data and My usage, in both cases without the buttons that change something. My usage keeps its
actions for the person's own keys and budgets. For a cost reader Cost data has no filters by key
metadata and suggests no cost centres, because both come from the key list. The same roles hold for the
API and for tools with a bearer token.

Both roles show personal data to more people than the admins. Clear with whoever is responsible for
data protection who gets them.

- **Keycloak**: create the realm roles `portal-reader` and `portal-cost-reader` and assign them to
  people or groups; the mapper that puts the realm roles into the ID token for admins carries them
  too. To use groups instead, add a Group Membership mapper to the ID token and set the role's
  `claim: groups`. Keep `Full group path` on, so that the value is the path, such as `/finance`:
  without it a group `finance` anywhere below another group gives the role as well.
- **Entra ID**: define app roles with the values `portal-reader` and `portal-cost-reader`, for
  members of the type Users/Groups, on the portal's app registration, and assign people or groups to
  them under Enterprise applications (assigning a group needs Entra ID P1; members of a group nested in
  it do not get the role). The ID token then carries them in the claim `roles`: set
  `oidc.adminClaim: roles`, with an app role for admins as well, or the `claim: roles` of each role. With
  the claim `groups` the value is the group's object ID, and a person in more than 200 groups gets
  no `groups` claim and so no role.
- **Tools**: a bearer token (`oidc.bearerAudience`) needs the value in the same claim of the access
  token. Give a job that fetches the FOCUS export the cost reader's value rather than the admin's;
  [focus-export.md](focus-export.md) has such a job, which uploads the files to object storage. Do not
  add its costs to the provider's bill: they are
  [estimates of the same calls](gateway.md#estimates-not-the-invoice).
- **Tools with Entra ID**: the app role belongs to the app registration that is the token's audience,
  which must not be the portal's own client. Set `requestedAccessTokenVersion` to `2` in its manifest,
  because the default gives v1.0 tokens, whose issuer is not the portal's, and set
  `oidc.bearerAudience` to its client ID. A job that signs in as itself needs an app role for members
  of the type Applications, added to the job's own registration under API permissions with admin
  consent; membership of a group that has the role does not give it one.

Choose a claim that only administrators can change, never one that people edit in their own profile.

Roles are read at sign-in and kept with the session. One given counts from the next sign-in; one taken
away at the provider lasts until the session ends, at most `sessionMaxAge` (default 10h). To end a
role at once for everyone, remove its `value` and let the pods restart. A changed `value` or `claim`
counts for new sign-ins only: whoever signed in before keeps the role until their session ends. After
correcting a `value` that gave the role to the wrong people, end all sessions with
`DELETE FROM auth_session` in the portal's database; everyone then signs in again. The log line
`signed in` names the roles of each sign-in, and `GET /api/v1/me` answers one's own as `roles`.

## Gateway policy

The gateway must read the key Secrets, enforce models, expiry and budgets, and send its access
log to the portal. Either let the chart render two AgentgatewayPolicies for the listener, or add
the same settings to your own policies.

With `gatewayPolicy.enabled: true` the chart renders, in the keys namespace:

- `<gateway.policyName>` (default `agentgateway-portal-keys`): `apiKeyAuthentication` with the
  key selector, the rule that admits a key's models until its expiry, and a global rate limit
  that counts each key's monthly budget in units of `keys.unitsPerCurrencyUnit` and, when enabled, its
  requests and tokens per minute. Set `gatewayPolicy.rateLimit.backendRef.name` and
  `gatewayPolicy.rateLimit.domain` to the rate limit service; that service must know the domain
  and the descriptors, the per-key limits come from the key's metadata.
- `<gateway.policyName>-access-log`: the access log as OTLP/HTTP to the portal's OTLP Service,
  with the attributes the journal reads.

Those policies own `traffic.apiKeyAuthentication`, `traffic.rateLimit` and `frontend.accessLog`
of the listener: agentgateway takes each of these fields from one policy. Put every rate limit and
access log attribute of that listener there, or leave the template off and copy the snippets.
`traffic.authorization` rules are collected from every policy instead, so another `Allow` rule
widens access. A policy on an HTTPRoute of the listener can replace the key check or the rate
limits for that route; the portal shows such policies as warnings (see the chart's
[README](../charts/agentgateway-portal/README.md#policies-on-the-listeners-routes)). The chart refuses to render the policies unless
`gateway.namespace` is the keys namespace. The policy name the portal checks is
`gateway.policyName` either way.

Details: the chart's [README](../charts/agentgateway-portal/README.md) and
[gateway.md](gateway.md) (the access log attributes and their CEL expressions).

# ADR-009: The portal writes only key objects; MCP servers come from Git

## Status

Accepted

Amended by [ADR-016](ADR-016-budget-amounts-in-configmaps-rendered-for-the-rate-limit-service.md) on
2026-12-16: the portal also writes the ConfigMap of its budget amounts and the rate limit
configuration it renders. It still never writes gateway objects.

## Date

2026-12-14

## Context

ADR-001 made labelled Secrets the store of keys and ConfigMaps their revisions, and narrowed the
portal's writes to them: RBAC in the keys namespace, and a ValidatingAdmissionPolicy that admits
the portal's ServiceAccount only to `Opaque` Secrets `vk-<name>-<generation>` with its label and
ConfigMaps `vk-<name>.v<N>`. ADR-003 gave remote clusters the same limits. Besides those, the
portal holds its leader Lease and writes events; it reads AgentgatewayModels,
AgentgatewayPolicies and HTTPRoutes.

By 2026-12-14 two lines of work touched other gateway objects:

- [#106](https://github.com/mahauber/agentgateway-portal/issues/106),
  [#107](https://github.com/mahauber/agentgateway-portal/issues/107) and
  [#108](https://github.com/mahauber/agentgateway-portal/issues/108), opened that day: MCP tool
  calls in the journal, a catalogue of the MCP servers people can use through the gateway, and a
  spike on serving it as an MCP Registry.
- [#62](https://github.com/mahauber/agentgateway-portal/issues/62): budget amounts for people,
  cost centres and tiers, which could be written into the key policy as CEL maps.

The owner decided both on 2026-12-14. #107 records it as its scope: "MCP servers are registered
through Git (GitOps) by the platform team; the portal never writes gateway objects and builds no
pull request logic (out of scope)." The owner's decisions in #62 say: "The portal never edits the
AgentgatewayPolicy."

## Decision

- **The portal writes key Secrets and revision ConfigMaps only**, besides its Lease and events. It
  never creates, changes or deletes Gateways, HTTPRoutes, AgentgatewayPolicies,
  AgentgatewayBackends, AgentgatewayModels or other gateway objects, in its own cluster or in a
  remote one.
- **The key policy is not the portal's to write at run time.** The chart renders it through Helm
  (`gatewayPolicy.enabled`), or the operator copies the documented snippets into their own
  manifests ([design.md](../design.md#gateway-side)). What the portal finds wrong there, such as a
  route policy that replaces the key check, it reports as a warning.
- **MCP servers are registered only through Git** by the platform team. The portal's MCP features
  read what the cluster and the journal hold: the backends, their routes and annotations set in Git
  (#107), and the gateway's access log (#106).
- **The portal opens no pull requests** against a repository of gateway objects either.

## Rationale

Confirmed by the owner on 2026-12-16:

- Gateway objects belong to the platform team and live in Git. Whatever the portal wrote beside
  them, GitOps or Helm would set back.
- Narrow rights limit the damage a compromised portal can do.

## Alternatives considered

### MCP servers registered in the portal

- The portal would write AgentgatewayBackends and HTTPRoutes for a server.
- Rejected by the owner (#107, out of scope).

### The portal proposes changes as pull requests

- The portal would open a pull request in the platform's GitOps repository instead of writing to
  the cluster.
- Rejected by the owner (#107, "no pull request logic").

### Budget amounts written into the AgentgatewayPolicy

- A CEL map in a `limitOverride` of the policy. The CRD limits an expression to 16384 characters,
  which ends a map keyed by cost centre at roughly 500 to 700 entries (estimated, #62, findings of
  2026-12-12), and Helm or the operator would also manage the policy the portal writes (#62,
  Unresolved Questions).
- Rejected by the owner on 2026-12-14 (#62).

## Consequences

- The RBAC and the admission policy of ADR-001 and ADR-003 stay as narrow as they are: a
  compromised portal can issue keys but cannot change a route, a backend or a policy.
- Changes to gateway objects go through whoever owns their manifests. The portal's warnings about
  them, for example route policies that override the key policy or offered budget modes no
  descriptor reads, are for that owner to act on.
- The MCP catalogue of #107 can show only what Git puts on the objects: owner, description,
  contact and classification as documented annotations. Who may use a server is an open question
  there, since the gateway's rules are CEL that the portal does not evaluate.
- RFC #62 (open) has the portal render the rate limit service's configuration, ConfigMaps that are
  not key objects. Accepting it needs its own ADR that amends this one.

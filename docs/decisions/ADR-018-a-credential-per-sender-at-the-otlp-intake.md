# ADR-018: A credential per sender at the OTLP intake

## Status

Accepted

## Date

2026-12-17

## Context

The journal takes the gateway's access log on the OTLP port `:4318/v1/logs` (ADR-004). Until now
only the chart's NetworkPolicy kept others away: anything that reached the port could write model
calls for any caller and any gateway, since a record names its gateway itself in the attribute
`portal.gateway`. With gateways in other clusters (ADR-003) more networks reach the port.

Issue [#114](https://github.com/mahauber/agentgateway-portal/issues/114) asked for authentication
per gateway, so that the gateway a record claims must match the credential that sent it, with the
mismatch refused and counted, rotation without a restart and without lost records, both the direct
path (gateway to portal) and the path through an OpenTelemetry Collector, and off by default.

What the senders can do, read in the source of agentgateway v1.8.1 and the CRDs of v1.8.0 on
2026-12-16:

- `frontend.accessLog.otlp` has no field for headers or TLS. Its export goes through the proxy's
  own backend path (`PolicyOtelHttpClient`, `call_reference_with_policies_untraced`), so an
  AgentgatewayPolicy with `backend.auth` or `backend.tls` on the `backendRef` (a Service or an
  AgentgatewayBackend) applies to it. `url` instead of `backendRef` gets only TLS with the system
  CAs.
- `backend.auth.secretRef` reads a value from a Secret in the policy's namespace; the controller
  resolves Secrets reactively and pushes the value to the proxies, so a changed Secret takes effect
  without a restart. There is no source for a ServiceAccount token or a token file.
- `backend.tls.mtlsCertificateRef` takes a client certificate from a Secret or, with kind `File`,
  from files on the proxy pod, which it watches and reloads.
- The exporter (`opentelemetry-otlp` 0.33.1 in both 1.8.0 and 1.8.1) retries 429, 502, 503, 504 and
  failures without a response up to three times, and drops every other answer, 401 and 403
  included: a refused credential loses its batch.
- The Collector sends a bearer token from a file it watches (`bearertokenauth`, `filename`), such
  as a projected, audience-bound ServiceAccount token.

The owner decided the design on 2026-12-16 and 2026-12-17.

## Decision

- **A gateway proves itself with a bearer token of its own.** It sends the token through an
  AgentgatewayPolicy with `backend.auth.secretRef` on an AgentgatewayBackend in its own namespace
  that points at the portal's OTLP Service, so no other gateway's export sends the token (HTTPRoutes
  of that namespace can, see Consequences); the chart renders both for the default gateway
  (`gatewayPolicy.accessLog.tokenSecret`).
- **The portal keeps only SHA-256 hashes** of the tokens, in a Secret with one key per gateway and
  one hash per line (`journal.intake.auth.tokenHashesSecret`), mounted and read again every ten
  seconds. It compares a presented token's hash with every loaded hash in constant time. A
  malformed Secret is refused at start and, on a reload, leaves the previous hashes in place, as
  does a reload that would leave a gateway that had a hash without any: an emptied Secret or key
  must not lock a gateway out unnoticed. Removing a gateway's last token takes a restart.
- **A Collector proves itself with its projected ServiceAccount token** for the audience
  `journal.intake.auth.tokenAudience`, which must not be one the API server accepts: the portal
  refuses the in-cluster names of the API server and, at start, the issuer of each Collector's
  cluster, since an ordinary API token of the ServiceAccount would pass otherwise. The portal checks it with a TokenReview in the Collector's
  cluster: its own, or the cluster of a remote gateway through that gateway's kubeconfig
  (`hack/remote-gateway.sh --token-review` grants the remote ServiceAccount `tokenreviews` `create`).
  A passed review is cached for a minute, never beyond the token's expiry, and a refused one for a
  minute in a cache of its own. At most four reviews run at once, each for at most five seconds; a
  request that finds no free review slot gets 503 at once instead of waiting, so requests with
  forged tokens cannot pile up behind the reviews. A token whose earlier review passed is then
  accepted again until it expires, so a Collector keeps sending while the slots are busy; that
  skips the minute's check of a deleted pod or ServiceAccount for as long as the slots stay busy.
- **Every credential maps to the gateways it may write for**: a token to its gateway, a Collector
  to the gateways listed in `journal.intake.auth.collectors`. A model call whose `portal.gateway`
  (`default` without it) is not among them is refused on its own, counted as
  `journal_records_ignored_total{reason="gateway_mismatch"}`, and the request is answered 200 with
  an OTLP partial success that counts the refused records; the rest of the request is written.
- **A request without a known credential gets 401**, counted in
  `journal_intake_unauthenticated_total` by `missing` and `unknown`; a TokenReview that fails gets
  503, which the sender retries.
- **Rotation keeps both tokens valid in between.** `hack/otlp-token.ts issue` adds the new hash,
  waits until every portal pod has loaded it (read from the gauge
  `journal_intake_credential_last_used_timestamp_seconds`, one series per loaded token), and only
  then writes the token into the gateway's Secret; `retire` removes an old hash once no pod has
  seen it for a while. The gateway never sends a token the portal does not know.
- **Off by default.** With hashes or Collectors configured and `journal.intake.auth.enabled` false
  the portal checks and counts but takes every request and writes every call; a call of a gateway
  the credential may not write for counts in `journal_records_gateway_mismatch_observed_total`. So
  a setup, wrong gateway claims included, can be watched before it is enforced. While it is not enforced and more than one gateway is configured, the gateway check
  (`GET /api/v1/gateway` and the UI) and the log at start warn.
- **No TLS in the portal.** Inside the cluster the intake stays plain HTTP behind its
  NetworkPolicy; a gateway or Collector in another cluster reaches it through an ingress that
  terminates TLS.

## Options considered

- **Mutual TLS with a CA and allowed client names.** agentgateway can send a client certificate,
  but the portal would have to serve TLS on 4318, every cluster would need a CA and an issuer, and
  an ingress in between would have to pass TLS through. Not now.
- **Pod certificates** (`podCertificate` projected volumes, stable in Kubernetes 1.37) through
  `mtlsCertificateRef` of kind `File` and an overlay of `AgentgatewayParameters`. Kubernetes ships
  no signer that issues client certificates, so it needs a signer of one's own, and it needs TLS at
  the portal as well. A later option; nothing in the credential map stands in its way.
- **Projected ServiceAccount tokens for gateways too.** agentgateway 1.8 cannot send one; copying
  it into a Secret would be a workaround with its own rotation.
- **`backend.auth.jwtSign`**, a JWT signed per request with a key from a Secret: no secret at the
  portal, but its tokens expire after the TTL, and a Collector's queue that retries later would
  send expired ones.
- **One policy on the portal's OTLP Service** instead of an AgentgatewayBackend per gateway. A
  policy on a Service applies to every proxy that calls that Service, so a second gateway in the
  same cluster would send the first one's token (tried on kind with 1.8.0 on 2026-12-20: a policy
  in the portal's namespace on its OTLP Service attached to the Gateway of another namespace, whose
  export then carried that token).
- **An attachment that only the access log uses.** The CRDs of v1.8.0 have none: the settings under
  `backend` of an AgentgatewayPolicy target a Gateway, ListenerSet, route, Service or
  AgentgatewayBackend, `frontend.accessLog.otlp` has no authentication of its own, and its `url`
  takes no policy (read on 2026-12-22). Two setups that keep the token from HTTPRoutes were tried on
  kind with 1.8.0 and 1.8.1 on 2026-12-22, both under `route-and-policy` (issue
  [#202](https://github.com/mahauber/agentgateway-portal/issues/202)). The chart uses neither;
  adopting one is left to the owner:
  - `backend.authorization` in the token policy with the action `Require` and the expression
    `!has(source.address)`. The proxy's own export has no client connection, so it still arrives with
    the token, while an HTTPRoute to the backend gets 403 and the copy of a `RequestMirror` filter is
    not sent. It rests on the proxy leaving `source` unset for its own calls, which its CEL reference
    does not promise. An invalid expression refuses the export as well, and its records are lost.
  - The backend, the token policy and the token's Secret in a namespace of their own, with a
    ReferenceGrant there that admits only AgentgatewayPolicies of the gateway's namespace. The access
    log still arrives with the token, while an HTTPRoute of the gateway's namespace to that backend
    gets `ResolvedRefs=False` with `RefNotPermitted` and sends nothing. It needs a namespace more per
    gateway.
- **The remote issuer's JWKS** instead of a TokenReview for Collectors in other clusters. The
  TokenReview goes through the kubeconfig and the egress the portal already has for that cluster,
  needs no key cache, and also refuses a token whose pod or ServiceAccount is gone.

## Consequences

- A credential binds a gateway's name to whoever may read its Secret or write AgentgatewayPolicies
  in its namespace: the agentgateway controller reads every Secret of the cluster, and a policy
  author there can attach the token to any route to the OTLP port. A gateway can still claim any
  caller or cost; the credential only fixes which gateway it speaks for.
- The credential also binds the gateway's name to whoever may create HTTPRoutes in its namespace and
  call the gateway: an HTTPRoute there whose backendRef is the token's AgentgatewayBackend sends with
  the token, and the intake writes its records for that gateway (tried on kind with 1.8.0 and 1.8.1 on
  2026-12-22; the same request through a backend without the token policy got 401). The NetworkPolicy
  of the OTLP port does not help, since the request comes from the gateway's proxy. So leaving
  HTTPRoutes in that namespace to those who may hold the token is a prerequisite before
  `journal.intake.auth.enabled`; `mise run test:kind` checks that the token is attached, so a version
  of agentgateway that changes it shows. Other route kinds were not tried.
- Under the agentgateway controller's default `AGW_BACKEND_REF_GRANT_MODE` `route`, a policy in
  any namespace may reference the AgentgatewayBackend of another namespace without a ReferenceGrant,
  and the token on that backend goes with its calls (tried on kind with 1.8.0 on 2026-12-20 with an
  access log policy). `route-and-policy` requires a ReferenceGrant for such a reference, so it is a
  prerequisite before `journal.intake.auth.enabled` in every cluster whose gateways send a token.
  Tried on kind with 1.8.0 and 1.8.1 on 2026-12-20: the reference is refused (the policy's status
  names the missing ReferenceGrant) and nothing is sent, while the chart's policies, which reference
  backends of their own namespace, keep working; `mise run test:kind` checks both. The mode covers
  every policy reference to another namespace, a Service included (tried with the access log to the
  portal's OTLP Service). So the chart renders a ReferenceGrant for each reference of its own
  policies to another namespace, the access log to the OTLP Service without
  `gatewayPolicy.accessLog.tokenSecret` and a rate limit Service in another namespace (owner's
  decision of 2026-12-20), and its policies work under either mode; `mise run test:kind` runs the
  whole stack under `route-and-policy` with the rate limit service in a namespace of its own.
- The portal can read the default gateway's token Secret through its own RBAC in the keys
  namespace; it writes the journal anyway.
- Anything that reaches the OTLP port can present a token that names a listed Collector's
  ServiceAccount and so cause a TokenReview, and by keeping the review slots busy it can make a
  Collector whose token has never passed a review get 503 and retry. The slots, the timeout and the
  caches bound what that costs the portal and the API server; the NetworkPolicy of the OTLP port
  bounds who can try. Such a request is also answered differently from one that names no listed
  ServiceAccount (a review, or 503 while the slots are taken), which tells the sender which
  ServiceAccounts are listed; making both alike would mean reviewing every token, so the
  difference stays.
- Hashes and Collectors are per installation, not per pod: every replica loads the same Secret and
  keeps its own last-use gauge, so the gauge has to be read on every pod.
- A rotation takes as long as the kubelet needs to update the mounted Secret, about a minute or
  two, plus ten seconds.

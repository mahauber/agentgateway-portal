# Gateway configuration for the journal

The journal records one priced model call per OTLP log record of agentgateway's access log. This
page lists what the gateway must export so that the journal can attribute each call and split its
cost by token direction. The attribute names are fixed: `journal.DefaultMapping` reads exactly
these, and the Helm chart renders them. Read against agentgateway 1.8.0.

## Export

An AgentgatewayPolicy on the Gateway or listener sends the access log to the OTLP port of the
portal's Service, with every attribute of [Caller attributes](#caller-attributes) and
[Cost per direction](#cost-per-direction) under `attributes.add` (one shown; Service name and
namespace as installed):

```yaml
spec:
  frontend:
    accessLog:
      attributes:
        add:
          - name: caller_kind
            expression: 'default(apiKey.name, "") != "" ? "virtual_key" : "person"'
      otlp:
        backendRef:
          kind: Service
          name: agentgateway-portal
          namespace: agentgateway-portal
          port: 4318
        protocol: HTTP
        path: /v1/logs
        filter: has(llm.requestModel)
```

- The journal takes OTLP/HTTP with protobuf bodies (`application/x-protobuf`), plain or gzip, on
  `/v1/logs`. A record without a model or a cost counts as `unpriced` and is not written.
- One request may carry at most `OTLP_MAX_RECORDS` records (chart value
  `journal.intake.maxRecords`, default 2048) in at most `OTLP_MAX_BODY_MIB` MiB (default 4); a
  larger one gets 413, which the gateway does not retry. agentgateway 1.8.0 sends at most 512
  records per request unless `OTEL_BLRP_MAX_EXPORT_BATCH_SIZE` says otherwise. While
  `OTLP_MAX_CONCURRENT_REQUESTS` requests run, the journal answers 503, which the gateway retries.
- Put the attributes under `accessLog.attributes`. The OTLP export takes them as long as
  `accessLog.otlp.attributes` is not set; once it is set, it replaces them for the export, and
  every attribute below must be listed there instead (`crates/agentgateway/src/proxy/httpproxy.rs`,
  lines 215 to 224 at v1.8.0).
- agentgateway leaves out an attribute whose expression fails or yields null, for example any
  `llm.cost.…` of a call the price catalog cannot price (`telemetry/log.rs`, lines 640 to 648).
  The journal treats a missing attribute as described in the tables.

## Attributes agentgateway writes itself

| Attribute | Journal field | Note |
|---|---|---|
| `agw.ai.usage.cost.total` | total cost | the exact decimal as a string; without it the record is `unpriced` |
| `agw.ai.original_model`, else `gen_ai.request.model` | model | the model the caller named |
| `gen_ai.request.model` | real model | the model that served the call |
| `gen_ai.usage.input_tokens` | input tokens | includes the tokens read from and written to the prompt cache |
| `gen_ai.usage.output_tokens` | output tokens | |
| `gen_ai.usage.cache_read.input_tokens` | cache read tokens | |
| `gen_ai.usage.cache_creation.input_tokens` | cache write tokens | |
| `http.response.status_code`, else `http.status` | HTTP status | |
| `jwt.sub` | caller of a person or machine | the subject of the validated JWT |

## Caller attributes

| Attribute | CEL expression | Journal use |
|---|---|---|
| `caller_kind` | `default(apiKey.name, "") != "" ? "virtual_key" : "person"` | `person`, `machine` or `virtual_key`; a record without it counts as `person`. A gateway with machine callers sets `machine` from a claim of its identity provider. |
| `virtual_key` | `apiKey.name` | the caller of a call with `caller_kind` `virtual_key`: the key's name, which stays the same across rotations |
| `cost_center` | `apiKey.cost_center` | the cost centre; a gateway whose tokens carry one reads it with `default(jwt.<claim>, apiKey.cost_center)` |
| `user_agent` | `request.headers["user-agent"]` | the client, as the product token of the User-Agent |
| `agent_namespace` | an expression that yields the agent's namespace for agent calls only | optional; when present, the call is an agent's and the namespace its caller |

A record with `caller_kind` `person` or `machine` but no `jwt.sub`, or `virtual_key` but no
`virtual_key`, counts as `no_caller` and is not written.

## Cost per direction

agentgateway 1.8.0 logs only the total cost; the cost of each direction reaches the access log only
through these attributes:

| Attribute | CEL expression |
|---|---|
| `agw.ai.usage.cost.output` | `llm.cost.output` |
| `agw.ai.usage.cost.reasoning` | `llm.cost.reasoning` |
| `agw.ai.usage.cost.output_audio` | `llm.cost.outputAudio` |
| `agw.ai.usage.cost.cache_read` | `llm.cost.cacheRead` |
| `agw.ai.usage.cost.cache_write` | `llm.cost.cacheWrite` |
| `agw.ai.usage.cost.cache_write_details.1h` | `"1h" in llm.cost.cacheWriteDetails ? llm.cost.cacheWriteDetails["1h"] : 0.0` |
| `agw.ai.usage.cost.cache_write_details.12h` | `"12h" in llm.cost.cacheWriteDetails ? llm.cost.cacheWriteDetails["12h"] : 0.0` |

The journal adds them up per direction in exact decimals:

- output: `output` + `reasoning` + `output_audio`;
- cache read: `cache_read`;
- cache write: `cache_write` + `cache_write_details.1h` + `cache_write_details.12h`;
- input: the total minus the three above, so it also holds the cost of input audio, pages and audio
  duration, and the four always add up to the total.

A record without at least one attribute of each of the three groups, with a part that is not a
non-negative decimal, or whose parts exceed the total, is written with all four parts 0 and counted
as `journal_records_unsplit_total`; the FOCUS export then puts its whole cost on the row of the
uncached input tokens.

What the source of v1.8.0 shows (read, not tried on a cluster):

- `llm.cost` is the `Breakdown` of the price catalog (`pub cost: Option<llm::catalog::Breakdown>`,
  `crates/agentgateway/src/cel/types.rs`, line 1722). CEL reads its fields `total`, `input`,
  `output`, `cacheRead`, `cacheWrite`, `reasoning`, `inputAudio`, `outputAudio`, `pages` and
  `audioDuration` as doubles, and `cacheWriteDetails` as a map that holds `1h` and `12h` only when
  they are not 0 (`DynamicType for Breakdown`, `crates/agentgateway/src/llm/catalog/mod.rs`, lines
  754 to 875).
- `total` is the sum of all of them, `cache_write_1h` and `cache_write_12h` included
  (`Breakdown::total`, `crates/agentgateway/src/llm/catalog/model.rs`, line 622). Reasoning and
  output audio tokens are taken out of the output tokens, input audio out of the input tokens, and
  priced at their own rate or that of their direction (`usage_for` in `llm/catalog/mod.rs`, line
  1012; `Rates::breakdown` in `llm/catalog/model.rs`, line 638).
- The access log carries the exact total as a string (`telemetry/log.rs`, lines 1857 and 2153); the
  parts as decimal strings go to trace spans only (lines 1858 to 1890). A double from CEL reaches
  OTLP as a number (`json_value_to_value_bag` and `to_any_value` in `telemetry/log.rs`); the
  journal reads doubles, integers and decimal strings.

Because CEL hands the parts over as doubles, a part with more than 15 significant digits comes
back rounded; the journal puts the difference on input, so the sum stays exact.

The price catalog decides what the cache parts hold: a model without a `cacheRead` or `cacheWrite`
rate has those tokens priced as input, so their cost is in `llm.cost.input`, and the cache part is
0 while the tokens are still counted. Give every model with prompt caching both rates.

## Calls without a price

A model without an entry in the price catalog has no `llm.cost`: the budget descriptor debits
nothing and the journal drops the record as `unpriced`. The chart's policy therefore refuses such
virtual-key calls with a response transformation; a gateway without the chart's policy can use the
same snippet:

```yaml
spec:
  traffic:
    transformation:
      response:
        metadata:
          agentgatewayPortalUnpriced: '(default(apiKey.name, "") != "" && default(llm.requestModel, "") != "" && !llm.streaming && response.code < 300 && !has(llm.costRates))'
        set:
          - name: ":status"
            value: 'default(metadata.agentgatewayPortalUnpriced, false) ? 403 : response.code'
          - name: content-type
            value: 'default(metadata.agentgatewayPortalUnpriced, false) ? "application/json" : default(response.headers["content-type"], null)'
        body: 'default(metadata.agentgatewayPortalUnpriced, false) ? toJson({"error": {"type": "invalid_request_error", "code": "model_not_priced", "message": "The model " + llm.requestModel + " has no price in the price catalog of the gateway. Virtual keys can call priced models only."}}) : null'
```

- `llm.costRates` is set when the catalog has rates for the model, also when they are 0 (`project`
  in `crates/agentgateway/src/llm/catalog/mod.rs`). A free model therefore needs an entry with
  the price 0, and its calls are recorded with 0 €.
- agentgateway 1.8 looks the model up in the catalog only for the response's CEL context
  (`LLMContext::from_llm_info`, `crates/agentgateway/src/cel/types.rs`); no request-phase rule sees
  the catalog. The refusal comes after the upstream answered, which may have billed the call.
- Streamed calls are not refused: `process_streaming` (`crates/agentgateway/src/llm/mod.rs`) builds
  their context without the catalog, so the rule skips `llm.streaming`, or it would refuse every
  streamed call. Read at v1.8.1, not tried.
- Tried on kind with 1.8.0 and 1.8.1 (`mise run test:kind`): a call to a model missing from the
  catalog answered 403 with the error above and left no journal row; a call to a model priced at 0
  answered 200 and was recorded with 0 €.

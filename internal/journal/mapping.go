package journal

// Mapping names, for each field of an Entry, the log record attributes it is read from. Each field
// lists attribute names in order of preference; the first one present in a record wins. CostOutput,
// CostCacheRead and CostCacheWrite are the exception: every attribute present in their lists is
// added up. A record has a cost per direction only when each of the three finds at least one
// attribute and their sum does not exceed the total cost; the input direction gets the rest.
// MetadataNames are the names of key metadata the journal records, each read from the attribute
// usage.MetadataAttributePrefix + name; the rest of a record's metadata is left out. The caller of
// a person or application is read from Person, and from Subject when Person finds no
// text of at most 255 bytes.
type Mapping struct {
	AgentNamespace []string
	Person         []string
	Subject        []string
	VirtualKey     []string
	CallerKind     []string
	CostCenter     []string
	Model          []string
	RealModel      []string
	InputTokens    []string
	OutputTokens   []string
	CacheRead      []string
	CacheWrite     []string
	Cost           []string
	CostOutput     []string
	CostCacheRead  []string
	CostCacheWrite []string
	HTTPStatus     []string
	Duration       []string
	UserAgent      []string
	Gateway        []string
	CallerName     []string
	Tier           []string
	MetadataNames  []string
}

// DefaultMapping returns the attribute names that agentgateway 1.8 writes into its access log,
// with the caller attributes, the cost per direction and the gateway's name that the gateway
// policy adds (docs/gateway.md), and no metadata names. A person or application is read from the
// attribute portal.person that the policy adds for a claim other than sub, else from jwt.sub. In
// 1.8 the input tokens include the tokens read from and written to the prompt cache, which are
// logged once more on their own.
func DefaultMapping() Mapping {
	return Mapping{
		AgentNamespace: []string{"agent_namespace"},
		Person:         []string{"portal.person"},
		Subject:        []string{"jwt.sub"},
		VirtualKey:     []string{"virtual_key"},
		CallerKind:     []string{"caller_kind"},
		CostCenter:     []string{"cost_center"},
		Model:          []string{"agw.ai.original_model", "gen_ai.request.model"},
		RealModel:      []string{"gen_ai.request.model"},
		InputTokens:    []string{"gen_ai.usage.input_tokens"},
		OutputTokens:   []string{"gen_ai.usage.output_tokens"},
		CacheRead:      []string{"gen_ai.usage.cache_read.input_tokens"},
		CacheWrite:     []string{"gen_ai.usage.cache_creation.input_tokens"},
		Cost:           []string{"agw.ai.usage.cost.total"},
		CostOutput:     []string{"agw.ai.usage.cost.output", "agw.ai.usage.cost.reasoning", "agw.ai.usage.cost.output_audio"},
		CostCacheRead:  []string{"agw.ai.usage.cost.cache_read"},
		CostCacheWrite: []string{
			"agw.ai.usage.cost.cache_write", "agw.ai.usage.cost.cache_write_details.1h",
			"agw.ai.usage.cost.cache_write_details.12h",
		},
		HTTPStatus: []string{"http.response.status_code", "http.status"},
		Duration:   []string{"duration"},
		UserAgent:  []string{"user_agent"},
		Gateway:    []string{"portal.gateway"},
		CallerName: []string{"portal.caller_name"},
		Tier:       []string{"portal.tier"},
	}
}

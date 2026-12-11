package journal

// Mapping names, for each field of an Entry, the log record attributes it is read from. Each field
// lists attribute names in order of preference; the first one present in a record wins.
type Mapping struct {
	AgentNamespace []string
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
	HTTPStatus     []string
	UserAgent      []string
}

// DefaultMapping returns the attribute names that agentgateway 1.8 writes into its access log,
// with the caller attributes that the gateway policy adds. In 1.8 the input tokens include the
// tokens read from and written to the prompt cache, which are logged once more on their own.
func DefaultMapping() Mapping {
	return Mapping{
		AgentNamespace: []string{"agent_namespace"},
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
		HTTPStatus:     []string{"http.response.status_code", "http.status"},
		UserAgent:      []string{"user_agent"},
	}
}

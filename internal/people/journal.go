package people

import "time"

const sumColumns = `
    caller_id, caller_name, cost_center, model, real_model, client, gateway, requests, unpriced_requests, input_tokens,
    output_tokens, cache_read_tokens, cache_write_tokens, cost_eur::text, last_call_at`

const (
	tiersSQL = `SELECT month::text, caller_id, gateway, tier, tiers, last_call_at
FROM journal_tier WHERE caller_id = ANY($1) ORDER BY month, caller_id, gateway`

	monthlySQL = `SELECT month::text, ` + sumColumns + `
FROM journal_monthly WHERE caller_kind = 'person' AND caller_id = ANY($1)
ORDER BY month, caller_id, cost_center, model, real_model, client, gateway, tags`

	dailySQL = `SELECT day::text, ` + sumColumns + `
FROM journal_daily WHERE caller_kind = 'person' AND caller_id = ANY($1)
ORDER BY day, caller_id, cost_center, model, real_model, client, gateway, tags`

	callsSQL = `
SELECT occurred_at, request_id, caller_id, caller_name, cost_center, model, real_model, client, gateway, input_tokens,
    output_tokens, cache_read_tokens, cache_write_tokens, cost_eur::text, unpriced, http_status, duration_ms, tier
FROM journal_event WHERE caller_kind = 'person' AND caller_id = ANY($1)
ORDER BY occurred_at, request_id`
)

type tierJSON struct {
	Month     string    `json:"month"`
	JournalID string    `json:"journal_id"`
	Gateway   string    `json:"gateway"`
	Tier      string    `json:"tier"`
	Tiers     []string  `json:"tiers"`
	LastCall  time.Time `json:"last_call"`
}

type sumsJSON struct {
	JournalID        string     `json:"journal_id"`
	Name             *string    `json:"name"`
	CostCenter       string     `json:"cost_center"`
	Model            string     `json:"model"`
	RealModel        string     `json:"real_model"`
	Client           string     `json:"client"`
	Gateway          string     `json:"gateway"`
	Calls            int64      `json:"calls"`
	UnpricedCalls    int64      `json:"unpriced_calls"`
	InputTokens      int64      `json:"input_tokens"`
	OutputTokens     int64      `json:"output_tokens"`
	CacheReadTokens  int64      `json:"cache_read_tokens"`
	CacheWriteTokens int64      `json:"cache_write_tokens"`
	Cost             string     `json:"cost"`
	LastCall         *time.Time `json:"last_call"`
}

type monthJSON struct {
	Month string `json:"month"`
	sumsJSON
}

type dayJSON struct {
	Day string `json:"day"`
	sumsJSON
}

type callJSON struct {
	Time             time.Time `json:"time"`
	RequestID        string    `json:"request_id"`
	JournalID        string    `json:"journal_id"`
	Name             *string   `json:"name"`
	CostCenter       string    `json:"cost_center"`
	Model            string    `json:"model"`
	RealModel        string    `json:"real_model"`
	Client           string    `json:"client"`
	Gateway          string    `json:"gateway"`
	InputTokens      int64     `json:"input_tokens"`
	OutputTokens     int64     `json:"output_tokens"`
	CacheReadTokens  int64     `json:"cache_read_tokens"`
	CacheWriteTokens int64     `json:"cache_write_tokens"`
	Cost             string    `json:"cost"`
	Unpriced         bool      `json:"unpriced"`
	HTTPStatus       *int16    `json:"http_status"`
	DurationMS       *int32    `json:"duration_ms"`
	Tier             *string   `json:"tier"`
}

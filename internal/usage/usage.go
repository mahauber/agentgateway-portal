// Package usage describes what the journal reports about the callers of the gateway.
package usage

import (
	"context"
	"regexp"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/money"
)

// CallerKind is the kind of caller the gateway logged.
type CallerKind string

// The caller kinds of the gateway's access log.
const (
	Agent      CallerKind = "agent"
	Person     CallerKind = "person"
	Machine    CallerKind = "machine"
	VirtualKey CallerKind = "virtual_key"
)

// DefaultGateway is the name of the gateway in the portal's own cluster. The journal records a call
// without a gateway attribute under it.
const DefaultGateway = "default"

var gatewayName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// ValidGateway reports whether name can name a gateway: 1 to 32 characters of a-z, 0-9 and "-",
// starting and ending with a letter or digit.
func ValidGateway(name string) bool {
	return gatewayName.MatchString(name)
}

// Total is what one caller spent in a month.
type Total struct {
	Spend    money.Units
	Calls    int64
	LastCall time.Time
	Client   string
}

// Tokens counts the tokens of a caller by direction.
type Tokens struct {
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
}

// ModelSpend is what one caller spent on one model in a month.
type ModelSpend struct {
	Model     string
	RealModel string
	Calls     int64
	Tokens    int64
	Spend     money.Units
	// Unpriced counts the calls among Calls that had no price and are recorded at 0.
	Unpriced int64
}

// Detail is the month of one caller.
type Detail struct {
	Total
	Tokens  Tokens
	ByModel []ModelSpend
}

// Day is what one caller spent on one day, in total and by model as the caller named it.
type Day struct {
	Day      time.Time
	Calls    int64
	Tokens   int64
	Spend    money.Units
	Unpriced int64
	ByModel  []ModelSpend
}

// Month is what one caller spent in a month through every gateway: the totals, the spend by model
// as the caller named it, the most expensive first, and the days with calls, the oldest first.
// Each sum is the exact sum of the journal rounded to units.
type Month struct {
	Spend    money.Units
	Calls    int64
	Unpriced int64
	Tokens   Tokens
	ByModel  []ModelSpend
	Days     []Day
}

// PriceLossWindow is how far back the journal looks for a model whose calls lost their price.
const PriceLossWindow = 7 * 24 * time.Hour

// PriceLoss is a model whose calls through one gateway had a price and then stopped having one,
// since each gateway prices with its own catalog: its last call with a price was at LastPriced, and Unpriced calls without a price followed, the first at
// FirstUnpriced. A model that is free by design has a price of 0 and never appears here, nor does
// a model that never had a price.
type PriceLoss struct {
	Gateway       string
	Model         string
	RealModel     string
	LastPriced    time.Time
	FirstUnpriced time.Time
	Unpriced      int64
}

// Source reports usage from the journal. Month is the first instant of a month in UTC. A gateway
// names the gateway whose calls count; an empty one counts the calls of every gateway.
type Source interface {
	Totals(ctx context.Context, gateway string, kind CallerKind, month time.Time) (map[string]Total, error)
	Detail(ctx context.Context, gateway string, kind CallerKind, caller string, month time.Time) (Detail, error)
	PriceLosses(ctx context.Context, since time.Time, gateway string, kind CallerKind, caller string) ([]PriceLoss, error)
}

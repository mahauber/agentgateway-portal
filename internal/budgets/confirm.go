package budgets

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

// Asker asks the rate limit service for a limit without counting; *ratelimit.Client is one.
type Asker interface {
	Check(ctx context.Context, addr, domain string, entries []ratelimit.Entry) (ratelimit.Answer, error)
}

// Confirmation is what the replicas of the rate limit service answer for an amount.
type Confirmation struct {
	// Confirmed reports that every replica answers what the configuration holds.
	Confirmed bool
	// Message says in a sentence how many replicas have not loaded the amount yet.
	Message string
	// Detail names each replica that answers otherwise and what it answers.
	Detail string
}

// Confirm asks every address of the rate limit service for the limit of the budget a sizes and
// reports whether each answers what cfg, the configuration the portal wrote, holds for it.
func Confirm(ctx context.Context, asker Asker, addrs []string, cfg *ratelimit.Config, a Amount) (Confirmation, error) {
	probe := Probe(a.Descriptor, a.Values)
	want, ok := cfg.Lookup(probe)

	var behind []string

	for _, addr := range addrs {
		got, err := asker.Check(ctx, addr, cfg.Domain(), probe)
		if err != nil {
			return Confirmation{}, err
		}

		if !matches(got, want, ok) {
			behind = append(behind, fmt.Sprintf("%s answers %s", addr, answered(got)))
		}
	}

	if len(behind) == 0 {
		return Confirmation{Confirmed: true}, nil
	}

	return Confirmation{
		Message: fmt.Sprintf("not yet loaded by %d of %d rate limit replicas", len(behind), len(addrs)),
		Detail:  strings.Join(behind, "; ") + "; the configuration holds " + expected(want, ok),
	}, nil
}

func matches(got ratelimit.Answer, want uint32, ok bool) bool {
	if !ok {
		return got.Limit == nil
	}

	return got.Limit != nil && *got.Limit == want && got.Monthly
}

func answered(a ratelimit.Answer) string {
	switch {
	case a.Limit == nil:
		return "no limit"
	case !a.Monthly:
		return strconv.FormatUint(uint64(*a.Limit), 10) + " units of another period than the month"
	default:
		return strconv.FormatUint(uint64(*a.Limit), 10) + " units"
	}
}

func expected(units uint32, ok bool) string {
	if !ok {
		return "no limit"
	}

	return strconv.FormatUint(uint64(units), 10) + " units"
}

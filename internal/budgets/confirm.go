package budgets

import (
	"context"
	"fmt"
	"strconv"

	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

// Asker asks the rate limit service for a limit without counting; *ratelimit.Client is one.
type Asker interface {
	Check(ctx context.Context, addr, domain string, entries []ratelimit.Entry) (ratelimit.Answer, error)
}

// Confirm asks every address of the rate limit service for the limit of the budget a sizes and
// reports whether each answers what cfg, the configuration the portal wrote, holds for it. The
// message says which address answers what when one does not.
func Confirm(ctx context.Context, asker Asker, addrs []string, cfg *ratelimit.Config, a Amount) (bool, string, error) {
	probe := Probe(a.Descriptor, a.Values)
	want, ok := cfg.Lookup(probe)

	for _, addr := range addrs {
		got, err := asker.Check(ctx, addr, cfg.Domain(), probe)
		if err != nil {
			return false, "", err
		}

		if !matches(got, want, ok) {
			return false, fmt.Sprintf("the rate limit service at %s answers %s, the configuration holds %s",
				addr, answered(got), expected(want, ok)), nil
		}
	}

	return true, "", nil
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

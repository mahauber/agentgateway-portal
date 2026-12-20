package budgets

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

// Asker asks the rate limit service for limits without counting; *ratelimit.Client is one.
type Asker interface {
	CheckMany(ctx context.Context, addr, domain string, descriptors [][]ratelimit.Entry) ([]ratelimit.Answer, error)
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

// Confirm asks every address of the rate limit service for the limits of the budgets that amounts
// size, in one batch per address, and reports for each amount whether every address answers what
// cfg, the configuration the portal wrote, holds for it. The confirmations are in the order of
// amounts.
func Confirm(ctx context.Context, asker Asker, addrs []string, cfg *ratelimit.Config, amounts []Amount) ([]Confirmation, error) {
	if len(amounts) == 0 {
		return nil, nil
	}

	probes := make([][]ratelimit.Entry, 0, len(amounts))
	for _, a := range amounts {
		probes = append(probes, Probe(a.Descriptor, a.Values))
	}

	behind := make([][]string, len(amounts))

	for _, addr := range addrs {
		got, err := asker.CheckMany(ctx, addr, cfg.Domain(), probes)
		if err != nil {
			return nil, err
		}

		if len(got) != len(probes) {
			return nil, errors.New("the rate limit service did not answer for each amount")
		}

		for i, p := range probes {
			want, ok := cfg.Lookup(p)
			if !matches(got[i], want, ok) {
				behind[i] = append(behind[i], fmt.Sprintf("%s answers %s", addr, answered(got[i])))
			}
		}
	}

	out := make([]Confirmation, len(amounts))

	for i, p := range probes {
		if len(behind[i]) == 0 {
			out[i] = Confirmation{Confirmed: true}

			continue
		}

		want, ok := cfg.Lookup(p)
		out[i] = Confirmation{
			Message: fmt.Sprintf("not yet loaded by %d of %d rate limit replicas", len(behind[i]), len(addrs)),
			Detail:  strings.Join(behind[i], "; ") + "; the configuration holds " + expected(want, ok),
		}
	}

	return out, nil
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

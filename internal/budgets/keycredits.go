package budgets

import (
	"context"
	"math/big"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/money"
)

// KeyCreditReader reads the units of the applied raises of each key of a gateway in a month,
// YYYY-MM; *Requests is one.
type KeyCreditReader interface {
	KeyCredits(ctx context.Context, gateway, month string) (map[string]int64, error)
}

// KeyCreditsOf returns the money the applied raises of month credited to each key of gateway, at
// perUnit budget units a unit of the currency; none without r.
func KeyCreditsOf(ctx context.Context, r KeyCreditReader, gateway string, month time.Time, perUnit int64) (map[string]money.Units, error) {
	out := map[string]money.Units{}
	if r == nil || perUnit <= 0 {
		return out, nil
	}

	units, err := r.KeyCredits(ctx, gateway, month.UTC().Format("2006-01"))
	if err != nil {
		return out, err
	}

	for name, n := range units {
		m, err := money.FromRat(big.NewRat(n, perUnit))
		if err != nil {
			return map[string]money.Units{}, err
		}

		out[name] = m
	}

	return out, nil
}

// Effective is a key's spend of the month as the gateway's counter sees it: the journal's spend
// less what raises credited, never below zero.
func Effective(spend, credited money.Units) money.Units {
	return max(spend-credited, 0)
}

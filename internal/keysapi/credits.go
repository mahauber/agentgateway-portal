package keysapi

import (
	"context"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
)

func (h *handler) withCredits(ctx context.Context) {
	credits, err := budgets.KeyCreditsOf(ctx, h.Credits, h.gw.Name, h.month(), h.UnitsPerCurrencyUnit)
	if err != nil {
		h.Log.WarnContext(ctx, "key credits unavailable", "gateway", h.gw.Name, "error", err)
	}

	h.credits = credits
}

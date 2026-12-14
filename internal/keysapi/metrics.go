package keysapi

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const warningTimeout = 5 * time.Second

// WarningCollector reports on every scrape how many keys with a Secret have spent at least each
// budget warning threshold of their monthly budget in the current month (UTC), by threshold and
// budget mode. It reports nothing when the keys or the journal cannot be read.
type WarningCollector struct {
	keys       *keys.Service
	usage      usage.Source
	thresholds budget.Thresholds
	log        *slog.Logger
	now        func() time.Time
	desc       *prometheus.Desc
}

// NewWarningCollector returns the collector of the gauge keys_budget_warning.
func NewWarningCollector(d Deps) *WarningCollector {
	if d.Now == nil {
		d.Now = time.Now
	}

	return &WarningCollector{
		keys:       d.Keys,
		usage:      d.Usage,
		thresholds: d.BudgetWarnings,
		log:        d.Log,
		now:        d.Now,
		desc: prometheus.NewDesc("keys_budget_warning",
			"Keys whose spend this month reached the budget warning threshold, by threshold in percent and budget mode.",
			[]string{"threshold", "budget_mode"}, nil),
	}
}

// Describe sends the description of the gauge.
func (c *WarningCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.desc
}

// Collect reads the keys and the journal's spend of the month and sends one sample per threshold
// and budget mode.
func (c *WarningCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), warningTimeout)
	defer cancel()

	list, err := c.keys.List(ctx)
	if err != nil {
		c.log.WarnContext(ctx, "budget warnings unavailable", "error", err)

		return
	}

	now := c.now().UTC()

	totals, err := c.usage.Totals(ctx, usage.VirtualKey, time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		c.log.WarnContext(ctx, "budget warnings unavailable", "error", err)

		return
	}

	type series struct {
		threshold int
		mode      budget.Mode
	}

	counts := map[series]int{}

	for _, k := range list {
		reached := c.thresholds.Reached(totals[k.Name].Spend, k.MonthlyBudget)

		for _, t := range c.thresholds {
			if t <= reached {
				counts[series{t, k.BudgetMode}]++
			}
		}
	}

	for _, t := range c.thresholds {
		for _, m := range budget.Modes {
			ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, float64(counts[series{t, m}]), strconv.Itoa(t), string(m))
		}
	}
}

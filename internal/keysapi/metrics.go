package keysapi

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const warningTimeout = 5 * time.Second

// WarningCollector reports on every scrape how many keys with a Secret have spent at least each
// budget warning threshold of their monthly budget in the current month (UTC), by gateway,
// threshold and budget mode, the spend less what raises credited this month. It reports nothing for
// a gateway whose keys or journal cannot be read.
type WarningCollector struct {
	gateways   []Gateway
	usage      usage.Source
	credits    budgets.KeyCreditReader
	perUnit    int64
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
		gateways:   d.Gateways,
		usage:      d.Usage,
		credits:    d.Credits,
		perUnit:    d.UnitsPerCurrencyUnit,
		thresholds: d.BudgetWarnings,
		log:        d.Log,
		now:        d.Now,
		desc: prometheus.NewDesc("keys_budget_warning",
			"Keys whose spend this month reached the budget warning threshold, by gateway, threshold in percent and budget mode.",
			[]string{"gateway", "threshold", "budget_mode"}, nil),
	}
}

// Describe sends the description of the gauge.
func (c *WarningCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.desc
}

// Collect reads the keys and the journal's spend of the month and sends one sample per gateway,
// threshold and budget mode.
func (c *WarningCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), warningTimeout)
	defer cancel()

	for _, g := range c.gateways {
		c.collect(ctx, g, ch)
	}
}

func (c *WarningCollector) collect(ctx context.Context, g Gateway, ch chan<- prometheus.Metric) {
	list, err := g.Keys.List(ctx)
	if err != nil {
		c.log.WarnContext(ctx, "budget warnings unavailable", "gateway", g.Name, "error", err)

		return
	}

	now := c.now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	totals, err := c.usage.Totals(ctx, g.Name, usage.VirtualKey, month)
	if err != nil {
		c.log.WarnContext(ctx, "budget warnings unavailable", "gateway", g.Name, "error", err)

		return
	}

	credits, err := budgets.KeyCreditsOf(ctx, c.credits, g.Name, month, c.perUnit)
	if err != nil {
		c.log.WarnContext(ctx, "key credits unavailable", "gateway", g.Name, "error", err)
	}

	type series struct {
		threshold int
		mode      budget.Mode
	}

	counts := map[series]int{}

	for _, k := range list {
		reached := c.thresholds.Reached(budgets.Effective(totals[k.Name].Spend, credits[k.Name]), k.MonthlyBudget)

		for _, t := range c.thresholds {
			if t <= reached {
				counts[series{t, k.BudgetMode}]++
			}
		}
	}

	for _, t := range c.thresholds {
		for _, m := range budget.Modes {
			ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, float64(counts[series{t, m}]), g.Name, strconv.Itoa(t), string(m))
		}
	}
}

// RotationCollector reports on every scrape how many keys of each gateway are due for rotation:
// managed keys with a rotation interval whose newest generation is older than that interval and
// that have not expired. It reports nothing for a gateway whose keys cannot be read.
type RotationCollector struct {
	gateways []Gateway
	log      *slog.Logger
	now      func() time.Time
	desc     *prometheus.Desc
}

// NewRotationCollector returns the collector of the gauge keys_rotation_due.
func NewRotationCollector(d Deps) *RotationCollector {
	if d.Now == nil {
		d.Now = time.Now
	}

	return &RotationCollector{
		gateways: d.Gateways,
		log:      d.Log,
		now:      d.Now,
		desc: prometheus.NewDesc("keys_rotation_due",
			"Keys whose scheduled rotation is due, by gateway.",
			[]string{"gateway"}, nil),
	}
}

// Describe sends the description of the gauge.
func (c *RotationCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.desc
}

// Collect reads the keys of every gateway and sends one sample per gateway.
func (c *RotationCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), warningTimeout)
	defer cancel()

	now := c.now()

	for _, g := range c.gateways {
		list, err := g.Keys.List(ctx)
		if err != nil {
			c.log.WarnContext(ctx, "rotation due unavailable", "gateway", g.Name, "error", err)

			continue
		}

		due := 0

		for _, k := range list {
			if k.RotationDueAt(now) {
				due++
			}
		}

		ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, float64(due), g.Name)
	}
}

package alerts

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/retention"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

// ErrUnknownChannel is the error of a test of a channel that the values do not define.
var ErrUnknownChannel = errors.New("alerts: unknown channel")

const (
	defaultInterval = time.Minute
	recordTimeout   = 10 * time.Second
	sharedTimeout   = 10 * time.Second

	defaultRetentionMonths = 13

	// DefaultMaxSendsPerRun is how many alerts one evaluation tries to send at most, unless
	// Options.MaxSendsPerRun says otherwise.
	DefaultMaxSendsPerRun = 100
	// SendReserve is the time an evaluation keeps for a send: it starts no send once less than this
	// is left of Options.RunTimeout. It is the timeout of one send.
	SendReserve = 15 * time.Second
	// MonthStartQuiet is how long after the start of a month (UTC) an evaluation leaves the shared
	// budgets alone, so that a counter of the old month read late is not filed under the new one.
	MonthStartQuiet = 2 * time.Minute
)

// Options configure the alerts. Channels are every channel the values define; AdminChannel names
// the one that receives the price losses and the alerts of shared budgets whose dimension names no
// channel, empty for none, and is never offered to keys. Rules.BudgetThresholds are also the
// thresholds of a shared budget whose dimension names none. Interval is
// how often the leader evaluates, by default a minute. RetentionMonths is how long the history keeps
// an alert after its latest try, by default 13 months. Currency is the ISO 4217 code of the amounts
// in the texts and the webhook body. RunTimeout bounds one evaluation, by default five sixths of
// Interval; MaxSendsPerRun is how many alerts it tries to send at most, by default
// DefaultMaxSendsPerRun. What is left waits for the next evaluation.
type Options struct {
	Channels        []Channel
	Currency        string
	AdminChannel    string
	Rules           Rules
	RetentionMonths int
	Interval        time.Duration
	RunTimeout      time.Duration
	MaxSendsPerRun  int
	Now             func() time.Time
}

// KeyChannels returns the names of the channels a key may choose: every channel but the admin
// channel.
func (o Options) KeyChannels() []string {
	out := []string{}

	for _, c := range o.Channels {
		if c.Name != o.AdminChannel {
			out = append(out, c.Name)
		}
	}

	return out
}

// Gateway is one gateway whose keys, and shared budgets unless Budgets is nil, the notifier reads.
type Gateway struct {
	Name string
	Keys interface {
		List(ctx context.Context) ([]keys.Key, error)
	}
	Budgets SharedBudgets
}

// Ledger remembers which alerts were sent; *Store is one.
type Ledger interface {
	Sent(ctx context.Context, a Alert) (bool, error)
	Record(ctx context.Context, a Alert, cause error, at time.Time) (Entry, error)
	List(ctx context.Context, limit int) ([]Entry, error)
	Prune(ctx context.Context, before time.Time) (int64, error)
}

// Poster sends an alert to a channel; *Sender is one.
type Poster interface {
	Send(ctx context.Context, c Channel, a Alert) error
}

// Notifier evaluates the rules on the leader and sends what is due, and sends the test messages
// admins ask for on any replica.
type Notifier struct {
	gateways []Gateway
	usage    usage.Source
	ledger   Ledger
	poster   Poster
	opts     Options
	requests Requests
	log      *slog.Logger
	deferred prometheus.Counter

	mu     sync.Mutex
	warned map[string]bool
}

// Requests lists the open requests for more budget of a month, YYYY-MM, as the API shows them;
// budgets.Feed is one.
type Requests interface {
	OpenRequests(ctx context.Context, month string) ([]budgets.RequestJSON, error)
}

// WithRequests makes the notifier alert the admin channel of each open request of the current
// month that r lists, and returns it.
func (n *Notifier) WithRequests(r Requests) *Notifier {
	n.requests = r

	return n
}

var _ manager.LeaderElectionRunnable = (*Notifier)(nil)

// NewNotifier returns the notifier of gateways, reading spend and price losses from u.
func NewNotifier(gateways []Gateway, u usage.Source, ledger Ledger, poster Poster, opts Options, log *slog.Logger) *Notifier {
	if opts.Interval <= 0 {
		opts.Interval = defaultInterval
	}

	if opts.Now == nil {
		opts.Now = time.Now
	}

	if opts.RetentionMonths <= 0 {
		opts.RetentionMonths = defaultRetentionMonths
	}

	if opts.RunTimeout <= 0 {
		opts.RunTimeout = opts.Interval * 5 / 6
	}

	if opts.MaxSendsPerRun <= 0 {
		opts.MaxSendsPerRun = DefaultMaxSendsPerRun
	}

	deferred := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "alerts_deferred_total",
		Help: "Due alerts that an evaluation left for the next one, because it reached its time or its number of sends.",
	})

	return &Notifier{
		gateways: gateways, usage: u, ledger: ledger, poster: poster, opts: opts, log: log, deferred: deferred,
		warned: map[string]bool{},
	}
}

// Metrics returns the counter alerts_deferred_total, which /metrics serves.
func (n *Notifier) Metrics() prometheus.Collector {
	return n.deferred
}

// NeedLeaderElection reports that the evaluation runs on the leader only.
func (*Notifier) NeedLeaderElection() bool {
	return true
}

// Start evaluates every Interval until ctx ends.
func (n *Notifier) Start(ctx context.Context) error {
	t := time.NewTicker(n.opts.Interval)
	defer t.Stop()

	for {
		if err := n.RunOnce(ctx); err != nil && ctx.Err() == nil {
			n.log.ErrorContext(ctx, "alerts", "error", err)
		}

		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// RunOnce deletes the alerts whose latest try is older than RetentionMonths, evaluates the rules
// and sends the due alerts that were not sent before: those of keys, lost prices and requests for
// more budget first, then those of shared budgets, at most MaxSendsPerRun and none once less than SendReserve is left of
// RunTimeout; the rest waits for the next run and counts in alerts_deferred_total. A failed send
// is recorded and tried again at the next run. Within MonthStartQuiet of the start of a month the
// shared budgets are not evaluated.
func (n *Notifier) RunOnce(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, n.opts.RunTimeout)
	defer cancel()

	now := n.opts.Now()

	var (
		due  []Alert
		errs []error
	)

	if pruned, err := n.ledger.Prune(ctx, retention.Cutoff(now, n.opts.RetentionMonths)); err != nil {
		errs = append(errs, err)
	} else if pruned > 0 {
		n.log.InfoContext(ctx, "alert history trimmed", "deleted", pruned)
	}

	for _, g := range n.gateways {
		list, err := g.Keys.List(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("alerts: gateway %s: %w", g.Name, err))

			continue
		}

		totals, err := n.usage.Totals(ctx, g.Name, usage.VirtualKey, monthOf(now))
		if err != nil {
			errs = append(errs, fmt.Errorf("alerts: gateway %s: %w", g.Name, err))
			totals = nil
		}

		due = append(due, KeyAlerts(g.Name, list, totals, n.opts.Rules, now)...)
	}

	if n.opts.AdminChannel != "" {
		losses, err := n.usage.PriceLosses(ctx, now.Add(-usage.PriceLossWindow), "", "", "")
		if err != nil {
			errs = append(errs, fmt.Errorf("alerts: price losses: %w", err))
		}

		due = append(due, PriceLossAlerts(losses, n.opts.AdminChannel)...)
	}

	if n.opts.AdminChannel != "" && n.requests != nil {
		open, err := n.requests.OpenRequests(ctx, monthOf(now).Format("2006-01"))
		if err != nil {
			errs = append(errs, fmt.Errorf("alerts: budget requests: %w", err))
		}

		due = append(due, BudgetRequestAlerts(open, n.opts.AdminChannel)...)
	}

	if now.Sub(monthOf(now)) >= MonthStartQuiet {
		shared, sharedErrs := n.sharedAlerts(ctx, now)
		due = append(due, shared...)
		errs = append(errs, sharedErrs...)
	}

	errs = append(errs, n.deliverAll(ctx, due, now)...)

	return errors.Join(errs...)
}

func (n *Notifier) sharedAlerts(ctx context.Context, now time.Time) ([]Alert, []error) {
	var (
		out  []Alert
		errs []error
	)

	for _, g := range n.gateways {
		if g.Budgets == nil {
			continue
		}

		settings := g.Budgets.Settings()
		n.warnSettings(ctx, g, settings)

		shared, err := sharedOf(ctx, g.Budgets)
		if err != nil {
			errs = append(errs, fmt.Errorf("alerts: budgets of gateway %s: %w", g.Name, err))

			continue
		}

		out = append(out, SharedBudgetAlerts(g.Name, shared, settings, n.opts.AdminChannel, n.opts.Rules.BudgetThresholds, now)...)
	}

	return out, errs
}

func (n *Notifier) warnSettings(ctx context.Context, g Gateway, settings budgets.Settings) {
	if len(settings.Alerts) == 0 {
		return
	}

	d, err := g.Budgets.Discovery(ctx)
	if err != nil {
		return
	}

	for _, w := range settings.AlertWarnings(d.Dimensions) {
		key := g.Name + "\x00" + w

		n.mu.Lock()
		seen := n.warned[key]
		n.warned[key] = true
		n.mu.Unlock()

		if !seen {
			n.log.WarnContext(ctx, "budget alert settings", "gateway", g.Name, "problem", w)
		}
	}
}

func (n *Notifier) deliverAll(ctx context.Context, due []Alert, now time.Time) []error {
	var (
		errs     []error
		sends    int
		deferred int
	)

	for _, a := range due {
		a.Currency = n.opts.Currency

		if ctx.Err() != nil {
			deferred++

			continue
		}

		sent, err := n.ledger.Sent(ctx, a)

		switch {
		case err != nil:
			if ctx.Err() != nil {
				deferred++
			} else {
				errs = append(errs, err)
			}

			continue
		case sent:
			continue
		case sends >= n.opts.MaxSendsPerRun || !n.timeForSend(ctx):
			deferred++

			continue
		}

		sends++

		if err := n.deliver(ctx, a, now); err != nil {
			errs = append(errs, err)
		}
	}

	if deferred > 0 {
		n.deferred.Add(float64(deferred))
		n.log.InfoContext(ctx, "alerts deferred to the next evaluation", "deferred", deferred, "sent_or_tried", sends)
	}

	return errs
}

func (*Notifier) timeForSend(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()

	return !ok || time.Until(deadline) >= SendReserve
}

func sharedOf(ctx context.Context, b SharedBudgets) ([]budgets.Budget, error) {
	ctx, cancel := context.WithTimeout(ctx, sharedTimeout)
	defer cancel()

	return b.Shared(ctx)
}

func (n *Notifier) deliver(ctx context.Context, a Alert, now time.Time) error {
	cause := n.send(ctx, a)

	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()

	if _, err := n.ledger.Record(rctx, a, cause, now); err != nil {
		return err
	}

	attrs := []any{"rule", a.Rule, "gateway", a.Gateway, "subject", a.Subject, "threshold", a.Threshold, "channel", a.Channel}
	if cause != nil {
		n.log.WarnContext(ctx, "alert not sent", append(attrs, "error", cause)...)
	} else {
		n.log.InfoContext(ctx, "alert sent", attrs...)
	}

	return nil
}

func (n *Notifier) send(ctx context.Context, a Alert) error {
	i := slices.IndexFunc(n.opts.Channels, func(c Channel) bool { return c.Name == a.Channel })
	if i < 0 {
		return fmt.Errorf("the channel %s is not configured", a.Channel)
	}

	return n.poster.Send(ctx, n.opts.Channels[i], a)
}

// Channels returns every channel the values define, in their order.
func (n *Notifier) Channels() []Channel {
	return slices.Clone(n.opts.Channels)
}

// AdminChannel returns the name of the admin channel, empty without one.
func (n *Notifier) AdminChannel() string {
	return n.opts.AdminChannel
}

// Test sends a test message to the channel name and records it in the history, sent or failed.
func (n *Notifier) Test(ctx context.Context, name string) (Entry, error) {
	if !slices.ContainsFunc(n.opts.Channels, func(c Channel) bool { return c.Name == name }) {
		return Entry{}, ErrUnknownChannel
	}

	now := n.opts.Now()
	a := Alert{Rule: RuleTest, Subject: name, Month: monthOf(now), Channel: name}
	cause := n.send(ctx, a)

	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()

	return n.ledger.Record(rctx, a, cause, now)
}

// History returns the newest limit alerts and test messages, the latest try first.
func (n *Notifier) History(ctx context.Context, limit int) ([]Entry, error) {
	return n.ledger.List(ctx, limit)
}

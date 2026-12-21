package alerts

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

// ErrUnknownChannel is the error of a test of a channel that the values do not define.
var ErrUnknownChannel = errors.New("alerts: unknown channel")

const (
	defaultInterval = time.Minute
	recordTimeout   = 10 * time.Second
	sharedTimeout   = 10 * time.Second

	defaultRetentionMonths = 13
)

// Options configure the alerts. Channels are every channel the values define; AdminChannel names
// the one that receives the price losses and the alerts of shared budgets whose dimension names no
// channel, empty for none, and is never offered to keys. Rules.BudgetThresholds are also the
// thresholds of a shared budget whose dimension names none. Interval is
// how often the leader evaluates, by default a minute. RetentionMonths is how long the history keeps
// an alert after its latest try, by default 13 months. Currency is the ISO 4217 code of the amounts
// in the texts and the webhook body.
type Options struct {
	Channels        []Channel
	Currency        string
	AdminChannel    string
	Rules           Rules
	RetentionMonths int
	Interval        time.Duration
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
	log      *slog.Logger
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

	return &Notifier{gateways: gateways, usage: u, ledger: ledger, poster: poster, opts: opts, log: log}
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
// and sends every due alert that was not sent before. A failed send is recorded and tried again at
// the next run.
func (n *Notifier) RunOnce(ctx context.Context) error {
	now := n.opts.Now()

	var (
		due  []Alert
		errs []error
	)

	if pruned, err := n.ledger.Prune(ctx, now.AddDate(0, -n.opts.RetentionMonths, 0)); err != nil {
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

	for _, g := range n.gateways {
		if g.Budgets == nil {
			continue
		}

		shared, err := sharedOf(ctx, g.Budgets)
		if err != nil {
			errs = append(errs, fmt.Errorf("alerts: budgets of gateway %s: %w", g.Name, err))

			continue
		}

		due = append(due, SharedBudgetAlerts(g.Name, shared, g.Budgets.Settings(), n.opts.AdminChannel,
			n.opts.Rules.BudgetThresholds, now)...)
	}

	if n.opts.AdminChannel != "" {
		losses, err := n.usage.PriceLosses(ctx, now.Add(-usage.PriceLossWindow), "", "", "")
		if err != nil {
			errs = append(errs, fmt.Errorf("alerts: price losses: %w", err))
		}

		due = append(due, PriceLossAlerts(losses, n.opts.AdminChannel)...)
	}

	for _, a := range due {
		a.Currency = n.opts.Currency
		if err := n.deliver(ctx, a, now); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

func sharedOf(ctx context.Context, b SharedBudgets) ([]budgets.Budget, error) {
	ctx, cancel := context.WithTimeout(ctx, sharedTimeout)
	defer cancel()

	return b.Shared(ctx)
}

func (n *Notifier) deliver(ctx context.Context, a Alert, now time.Time) error {
	sent, err := n.ledger.Sent(ctx, a)
	if err != nil || sent {
		return err
	}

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

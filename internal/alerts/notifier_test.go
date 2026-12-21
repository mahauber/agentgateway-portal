package alerts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

type ledgerKey struct {
	rule      Rule
	gateway   string
	subject   string
	realModel string
	threshold int
	month     time.Time
}

type memoryLedger struct {
	mu      sync.Mutex
	entries []Entry
	index   map[ledgerKey]int
}

func newLedger() *memoryLedger {
	return &memoryLedger{index: map[ledgerKey]int{}}
}

func keyOf(a Alert) ledgerKey {
	return ledgerKey{a.Rule, a.Gateway, a.Subject, a.RealModel, a.Threshold, a.Month}
}

func (l *memoryLedger) Sent(_ context.Context, a Alert) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	i, ok := l.index[keyOf(a)]

	return ok && a.Rule != RuleTest && l.entries[i].Status == StatusSent, nil
}

func (l *memoryLedger) Record(_ context.Context, a Alert, cause error, at time.Time) (Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	status, reason := StatusSent, ""
	if cause != nil {
		status, reason = StatusFailed, cause.Error()
	}

	if i, ok := l.index[keyOf(a)]; ok && a.Rule != RuleTest {
		e := &l.entries[i]
		if e.Status == StatusSent {
			return Entry{}, nil
		}

		e.Status, e.Error, e.Attempts, e.LastAt = status, reason, e.Attempts+1, at

		return *e, nil
	}

	e := Entry{
		ID: int64(len(l.entries) + 1), Rule: a.Rule, Gateway: a.Gateway, Subject: a.Subject, RealModel: a.RealModel,
		Threshold: a.Threshold, Month: a.Month, Channel: a.Channel, Status: status, Attempts: 1, Error: reason,
		Message: a.Text(), FirstAt: at, LastAt: at,
	}
	l.entries = append(l.entries, e)
	l.index[keyOf(a)] = len(l.entries) - 1

	return e, nil
}

func (l *memoryLedger) List(_ context.Context, limit int) ([]Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	out := slices.Clone(l.entries)
	slices.Reverse(out)

	return out[:min(limit, len(out))], nil
}

func (l *memoryLedger) Prune(_ context.Context, before time.Time) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	kept := l.entries[:0]

	for _, e := range l.entries {
		if !e.LastAt.Before(before) {
			kept = append(kept, e)
		}
	}

	pruned := int64(len(l.entries) - len(kept))
	l.entries = kept
	l.index = map[ledgerKey]int{}

	for i, e := range l.entries {
		if e.Rule != RuleTest {
			l.index[ledgerKey{e.Rule, e.Gateway, e.Subject, e.RealModel, e.Threshold, e.Month}] = i
		}
	}

	return pruned, nil
}

func (l *memoryLedger) summary() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	out := []string{}
	for _, e := range l.entries {
		out = append(out, fmt.Sprintf("%s %s/%s %d %s %s %d", e.Rule, e.Gateway, e.Subject, e.Threshold, e.Channel, e.Status, e.Attempts))
	}

	return out
}

type recordingPoster struct {
	mu   sync.Mutex
	fail map[string]error
	sent []string
}

func (p *recordingPoster) Send(_ context.Context, c Channel, a Alert) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if err := p.fail[c.Name]; err != nil {
		return err
	}

	p.sent = append(p.sent, fmt.Sprintf("%s:%s %s/%s %d", c.Name, a.Rule, a.Gateway, a.Subject, a.Threshold))

	return nil
}

func (p *recordingPoster) take() []string {
	p.mu.Lock()
	defer p.mu.Unlock()

	out := p.sent
	p.sent = nil

	return out
}

type fakeUsage struct {
	mu     sync.Mutex
	totals map[string]map[string]usage.Total
	losses []usage.PriceLoss
	err    error
}

func (u *fakeUsage) Totals(_ context.Context, gateway string, _ usage.CallerKind, _ time.Time) (map[string]usage.Total, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	return u.totals[gateway], u.err
}

func (u *fakeUsage) Detail(context.Context, string, usage.CallerKind, string, time.Time) (usage.Detail, error) {
	return usage.Detail{}, errors.New("not used")
}

func (u *fakeUsage) PriceLosses(context.Context, time.Time, string, usage.CallerKind, string) ([]usage.PriceLoss, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	return slices.Clone(u.losses), u.err
}

func (u *fakeUsage) spend(gateway, key string, whole int64) {
	u.mu.Lock()
	defer u.mu.Unlock()

	if u.totals[gateway] == nil {
		u.totals[gateway] = map[string]usage.Total{}
	}

	u.totals[gateway][key] = usage.Total{Spend: money.Units(whole) * money.PerUnit}
}

type keyList []keys.Key

func (l keyList) List(context.Context) ([]keys.Key, error) {
	return slices.Clone(l), nil
}

type fixture struct {
	usage  *fakeUsage
	ledger *memoryLedger
	poster *recordingPoster
	clock  *time.Time
	n      *Notifier
	logs   *bytes.Buffer
}

func newFixture(gateways []Gateway, admin string, mutate ...func(*Options)) *fixture {
	now := testNow
	f := &fixture{
		usage:  &fakeUsage{totals: map[string]map[string]usage.Total{}},
		ledger: newLedger(),
		poster: &recordingPoster{fail: map[string]error{}},
		clock:  &now,
		logs:   &bytes.Buffer{},
	}

	opts := Options{
		Channels:     []Channel{{Name: "team", Type: Slack}, {Name: "other", Type: Teams}, {Name: "admins", Type: Webhook}},
		Currency:     "EUR",
		AdminChannel: admin,
		Rules:        testRules,
		Now:          func() time.Time { return *f.clock },
	}

	for _, m := range mutate {
		m(&opts)
	}

	f.n = NewNotifier(gateways, f.usage, f.ledger, f.poster, opts, slog.New(slog.NewTextHandler(f.logs, nil)))

	return f
}

func TestNotifier_RunOnce_sendsOncePerThresholdAndMonth(t *testing.T) {
	t.Parallel()

	a := testKey("team-a")
	f := newFixture([]Gateway{{Name: "default", Keys: keyList{a}}}, "")

	run := func(what string, want ...string) {
		t.Helper()

		if err := f.n.RunOnce(t.Context()); err != nil {
			t.Fatalf("%s: %v", what, err)
		}

		if got := strings.Join(f.poster.take(), "\n"); got != strings.Join(want, "\n") {
			t.Errorf("%s: sent\n%s\nwant\n%s", what, got, strings.Join(want, "\n"))
		}
	}

	run("below every threshold")

	f.usage.spend("default", "team-a", 85)
	run("at 85 %", "team:budget default/team-a 80")
	run("again at 85 %")

	f.usage.spend("default", "team-a", 120)
	run("at 120 %", "team:budget default/team-a 100")
	run("again at 120 %")

	*f.clock = time.Date(2027, 1, 1, 0, 0, 1, 0, time.UTC)

	run("next month, same spend", "team:budget default/team-a 80", "team:budget default/team-a 100")
	run("next month again")

	expect := []string{
		"budget default/team-a 80 team sent 1", "budget default/team-a 100 team sent 1",
		"budget default/team-a 80 team sent 1", "budget default/team-a 100 team sent 1",
	}
	if got := f.ledger.summary(); !slices.Equal(got, expect) {
		t.Errorf("ledger = %q, want %q", got, expect)
	}

	if msg := f.ledger.entries[0].Message; !strings.Contains(msg, "monthly budget: 85.00 EUR of 100.00 EUR in December 2026") {
		t.Errorf("message = %q, want the amounts in the currency of the options", msg)
	}
}

func TestNotifier_RunOnce_retriesFailures(t *testing.T) {
	t.Parallel()

	a := testKey("team-a")
	a.Expires = testNow.Add(2 * day)
	a.Generations = []keys.Generation{{Number: 1, Expires: a.Expires}}

	gone := testKey("gone")
	gone.Alerts.Channel = "removed"
	gone.Expires = a.Expires
	gone.Generations = a.Generations

	f := newFixture([]Gateway{{Name: "default", Keys: keyList{a, gone}}}, "")
	f.poster.fail["team"] = errors.New("the channel answered 500")

	for range 2 {
		if err := f.n.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	f.poster.fail["team"] = nil

	if err := f.n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	if err := f.n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	want := []string{"expiry default/team-a 0 team sent 3", "expiry default/gone 0 removed failed 4"}
	if got := f.ledger.summary(); !slices.Equal(got, want) {
		t.Errorf("ledger = %q, want %q", got, want)
	}

	if !strings.Contains(f.logs.String(), "the channel removed is not configured") {
		t.Errorf("logs do not name the missing channel:\n%s", f.logs.String())
	}
}

func TestNotifier_RunOnce_priceLossesToTheAdminChannelOnly(t *testing.T) {
	t.Parallel()

	loss := usage.PriceLoss{Gateway: "default", Model: "chat", RealModel: "chat", LastPriced: testNow.Add(-day), FirstUnpriced: testNow.Add(-time.Hour), Unpriced: 4}

	without := newFixture(nil, "")
	without.usage.losses = []usage.PriceLoss{loss}

	with := newFixture(nil, "admins")
	with.usage.losses = []usage.PriceLoss{loss}

	for _, f := range []*fixture{without, with, with} {
		if err := f.n.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	if got := without.poster.take(); len(got) != 0 {
		t.Errorf("without an admin channel sent %q", got)
	}

	if got, want := with.poster.take(), []string{"admins:price_loss default/chat 0"}; !slices.Equal(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
}

func TestNotifier_RunOnce_gatewaysAndUsageErrors(t *testing.T) {
	t.Parallel()

	a := testKey("team-a")
	a.Expires = testNow.Add(day)
	a.Generations = []keys.Generation{{Number: 1, Expires: a.Expires}}

	f := newFixture([]Gateway{{Name: "default", Keys: keyList{a}}, {Name: "staging", Keys: keyList{a}}}, "admins")
	f.usage.err = errors.New("journal down")

	err := f.n.RunOnce(t.Context())
	if err == nil || !strings.Contains(err.Error(), "journal down") {
		t.Errorf("RunOnce() = %v, want the journal's error", err)
	}

	want := []string{"team:expiry default/team-a 0", "team:expiry staging/team-a 0"}
	if got := f.poster.take(); !slices.Equal(got, want) {
		t.Errorf("sent %q, want %q: the expiry needs no journal", got, want)
	}
}

func TestNotifier_Test(t *testing.T) {
	t.Parallel()

	f := newFixture(nil, "admins")
	f.poster.fail["other"] = errors.New("the channel answered 400")

	for _, name := range []string{"team", "team", "other"} {
		if _, err := f.n.Test(t.Context(), name); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := f.n.Test(t.Context(), "nope"); !errors.Is(err, ErrUnknownChannel) {
		t.Errorf("Test(nope) = %v, want ErrUnknownChannel", err)
	}

	want := []string{"test /team 0 team sent 1", "test /team 0 team sent 1", "test /other 0 other failed 1"}
	if got := f.ledger.summary(); !slices.Equal(got, want) {
		t.Errorf("ledger = %q, want %q", got, want)
	}

	if got := f.n.Channels(); len(got) != 3 || f.n.AdminChannel() != "admins" {
		t.Errorf("Channels() = %v, AdminChannel() = %q", got, f.n.AdminChannel())
	}
}

func TestOptions_KeyChannels(t *testing.T) {
	t.Parallel()

	o := Options{Channels: []Channel{{Name: "team"}, {Name: "admins"}, {Name: "other"}}, AdminChannel: "admins"}
	if got, want := o.KeyChannels(), []string{"team", "other"}; !slices.Equal(got, want) {
		t.Errorf("KeyChannels() = %q, want %q", got, want)
	}
}

type openRequests []budgets.RequestJSON

func (o openRequests) OpenRequests(_ context.Context, month string) ([]budgets.RequestJSON, error) {
	var out []budgets.RequestJSON

	for _, r := range o {
		if r.Month == month {
			out = append(out, r)
		}
	}

	return out, nil
}

func TestNotifier_RunOnce_budgetRequestsToTheAdminChannelOnce(t *testing.T) {
	t.Parallel()

	requests := openRequests{
		{
			ID: 7, Gateway: "default", Month: "2026-12", State: budgets.RequestOpen, Requester: budgets.ActorJSON{Name: "Alice"},
			Target: budgets.TargetJSON{Kind: budgets.TargetKey, Key: "ci"}, Amount: 5 * money.PerUnit, Reason: "release",
		},
		{
			ID: 8, Gateway: "default", Month: "2026-11", State: budgets.RequestOpen, Requester: budgets.ActorJSON{Name: "Bob"},
			Target: budgets.TargetJSON{Kind: budgets.TargetKey, Key: "ci"}, Amount: money.PerUnit, Reason: "old",
		},
	}

	without := newFixture(nil, "")
	without.n.WithRequests(requests)

	with := newFixture(nil, "admins")
	with.n.WithRequests(requests)

	for _, f := range []*fixture{without, with, with} {
		if err := f.n.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	if got := without.poster.take(); len(got) != 0 {
		t.Errorf("without an admin channel sent %q", got)
	}

	if got, want := with.poster.take(), []string{"admins:budget_request default/7 0"}; !slices.Equal(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
}

func TestNotifier_RunOnce_sendsBudgetRequestsBeforeSharedBudgets(t *testing.T) {
	t.Parallel()

	def := &fakeShared{}
	def.set(costCenter("CC-1", 100, 200))

	f := newFixture([]Gateway{{Name: "default", Keys: keyList{}, Budgets: def}}, "admins", func(o *Options) {
		o.MaxSendsPerRun = 1
	})
	f.n.WithRequests(openRequests{{
		ID: 7, Gateway: "default", Month: "2026-12", State: budgets.RequestOpen, Requester: budgets.ActorJSON{Name: "Alice"},
		Target: budgets.TargetJSON{Kind: budgets.TargetKey, Key: "ci"}, Amount: 5 * money.PerUnit, Reason: "release",
	}})

	if err := f.n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	if got, want := f.poster.take(), []string{"admins:budget_request default/7 0"}; !slices.Equal(got, want) {
		t.Errorf("first run sent %q, want %q", got, want)
	}

	if err := f.n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	if got, want := f.poster.take(), []string{`admins:cost_center_budget default/["cost_center","CC-1"] 80`}; !slices.Equal(got, want) {
		t.Errorf("second run sent %q, want %q", got, want)
	}
}

package budgets

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

// PerTier returns the dimensions with one counter per tier and person, between which the use of a
// person moves with the tier: their entries are one tier, the person and else fixed values only.
// There are none when the dimensions name tiers under several entry names, because the journal
// records one tier a call and cannot tell which entry it belongs to.
func (d Discovery) PerTier() []Dimension {
	var (
		out   []Dimension
		names []string
	)

	for _, dim := range d.Dimensions {
		tiers, others := 0, 0

		for _, e := range dim.Entries {
			switch {
			case e.Field == Tier:
				tiers++

				if !slices.Contains(names, e.Name) {
					names = append(names, e.Name)
				}
			case e.Field != Caller && (e.Field != Organisation || e.Value == ""):
				others++
			}
		}

		if tiers == 1 && others == 0 && dim.Person() >= 0 {
			out = append(out, dim)
		}
	}

	if len(names) > 1 {
		return nil
	}

	return out
}

func (d Dimension) tierEntries(tier, person string) []ratelimit.Entry {
	out := make([]ratelimit.Entry, 0, len(d.Entries))

	for _, e := range d.Entries {
		value := e.Value

		switch e.Field {
		case Tier:
			value = tier
		case Caller:
			value = person
		case CostCenter, Model, Organisation:
		}

		out = append(out, ratelimit.Entry{Key: e.Name, Value: value})
	}

	return out
}

func valuesIn(entries []ratelimit.Entry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Value)
	}

	return out
}

// CarryOf returns what to add to the counter of the tier current so that it holds the person's
// whole use of the month. counters are where the counters of the other tiers stand, credits taken
// off, and carried what carry-overs have added to the counter of each tier. A counter less what was
// carried onto it is the use in its own tier, so the use of the other tiers less what current already
// got of it is missing on current; it is negative after a credit in another tier.
func CarryOf(current string, counters, carried map[string]int64) int64 {
	units := -carried[current]

	for tier, counter := range counters {
		if tier != current {
			units += counter - carried[tier]
		}
	}

	return units
}

// CounterService is the rate limit service as a carry-over uses it; *ratelimit.Client is one.
type CounterService interface {
	CreditService
	ReadMany(ctx context.Context, addr, domain string, descriptors []ratelimit.Descriptor) ([]ratelimit.Answer, error)
	Debit(ctx context.Context, addr, domain string, d ratelimit.Descriptor, units uint64) (ratelimit.Answer, error)
}

// CarryReader tells what was carried over; *CarryOvers is one.
type CarryReader interface {
	Carried(ctx context.Context, gateway, month string, people []string) ([]Carried, error)
}

// CarryState is what was carried over in a month between the tiers of one budget of a person.
type CarryState struct {
	// Carried is the sum of the carry-overs onto each tier's counter.
	Carried map[string]int64
	// Times are when they began, those that failed included.
	Times []time.Time
	// Total and Tiers are those of the newest (CarrySize).
	Total int64
	Tiers []string
}

// CarrySize is what is to be carried over: Units onto a counter that stands at Counter. Total is the
// person's use of the month in all tiers before credits, which never falls unless counters are lost,
// and Tiers are those with use in it. Lost reports that it fell; Units are then only recorded, so that
// the sums start from the counters as they stand, and never sent.
type CarrySize struct {
	Units   int64
	Counter int64
	Total   int64
	Tiers   []string
	Lost    bool
}

// CarrySizer sizes a carry-over by what was carried over so far. raised reads what raises took off the
// budgets of the gateway in the month, on the connection that Begin holds meanwhile; a CarrySizer must
// not take another one of the pool.
type CarrySizer func(ctx context.Context, st CarryState, raised func(context.Context) ([]Raised, error)) (CarrySize, error)

// CarryLedger records carry-overs; *CarryOvers is one.
type CarryLedger interface {
	CarryReader
	States(ctx context.Context, gateway, month string) (map[string]CarryState, error)
	Raised(ctx context.Context, gateway, month string) ([]Raised, error)
	Begin(ctx context.Context, x CarryOver, size CarrySizer) (CarryOver, bool, error)
	Finish(ctx context.Context, x CarryOver, state RaiseState, cause error) (bool, error)
	Unsettled(ctx context.Context, gateway, month string, after time.Duration) ([]CarryOver, error)
	CreditedSince(ctx context.Context, x CarryOver) (applied, possible int64, err error)
}

// TierJournal tells whose calls of a month name more than one tier; *journal.Store is one.
type TierJournal interface {
	TierChanges(ctx context.Context, gateway string, month time.Time) ([]journal.TierChange, error)
}

// WithCarryOvers makes the usage show what was carried over between tiers, read from r, and reads and
// changes counters beyond their limit through c, nil for the address of the settings or of the
// policies' backendRef. It returns the usage.
func (s *Usage) WithCarryOvers(r CarryReader, c CounterService) *Usage {
	s.carried, s.counters = r, c

	return s
}

func (s *Usage) counterService(d Discovery) CounterService {
	if s.counters != nil {
		return s.counters
	}

	return serviceOf(s.settings, d)
}

type counterReader struct {
	service CounterService
	domain  string
	addrs   []string
}

func (r counterReader) read(ctx context.Context, list [][]ratelimit.Entry) ([]int64, string, error) {
	errs := []error{ErrUnavailable}

	for i, addr := range r.addrs {
		units, err := r.readAt(ctx, addr, len(r.addrs)-i, list)

		switch {
		case err == nil, errors.Is(err, ErrNoCounter):
			return units, addr, err
		default:
			errs = append(errs, err)
		}
	}

	return nil, "", errors.Join(errs...)
}

func (r counterReader) readAt(ctx context.Context, addr string, left int, list [][]ratelimit.Entry) ([]int64, error) {
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(left))
		defer cancel()
	}

	descriptors := make([]ratelimit.Descriptor, 0, len(list))
	for _, entries := range list {
		descriptors = append(descriptors, ratelimit.Descriptor{Entries: entries})
	}

	answers, err := r.ask(ctx, addr, descriptors)
	if err != nil {
		return nil, err
	}

	var (
		out    = make([]int64, len(list))
		beyond []ratelimit.Descriptor
		at     []int
	)

	for i, a := range answers {
		n, ok := a.Counter()
		out[i] = n

		if !ok || beyondLimit(a) {
			beyond, at = append(beyond, ratelimit.Uncapped(list[i])), append(at, i)
		}
	}

	if len(beyond) == 0 {
		return out, nil
	}

	if answers, err = r.ask(ctx, addr, beyond); err != nil {
		return nil, err
	}

	for i, a := range answers {
		n, ok := a.Counter()

		switch {
		case !ok:
			return nil, ErrNoCounter
		case a.OverLimit:
			return nil, ErrCachedCounter
		}

		out[at[i]] = n
	}

	return out, nil
}

func beyondLimit(a ratelimit.Answer) bool {
	return a.OverLimit && *a.Limit < ratelimit.MaxUnits
}

// ErrCachedCounter is returned when the rate limit service calls a counter beyond a smaller limit used
// up also under the largest one: it answers from its local cache and does not say where the counter
// stands.
var ErrCachedCounter = errors.New("the rate limit service answers a used-up counter from its local cache; it needs LOCAL_CACHE_SIZE_IN_BYTES=0")

func (r counterReader) ask(ctx context.Context, addr string, descriptors []ratelimit.Descriptor) ([]ratelimit.Answer, error) {
	answers, err := r.service.ReadMany(ctx, addr, r.domain, descriptors)
	if err == nil && len(answers) != len(descriptors) {
		err = fmt.Errorf("ratelimit %s: an answer for each descriptor is missing", addr)
	}

	return answers, err
}

const monthEdge = 2 * time.Minute

// Carrier runs on the leader and, every Interval, keeps the budget of each person whose tier changed
// this month one: it adds the use in the other tiers to the counter of the tier of the person's
// newest call. What it adds is recorded as pending before the rate limit service gets it, and a
// person has one carry-over at a time that is not settled, so two leaders for a moment, a stop in
// between or a missing answer never add it twice. After, longer than Timeout, is when it reads the
// counter to settle a carry-over without an outcome. A person gets at most PerHour carry-overs of a
// budget in an hour, 0 for any number, so that calls that name two tiers in turn do not write a row
// every Interval. It rests for two minutes on both sides of the end of a month, when its clock and the
// service's may name different months.
type Carrier struct {
	Usage    *Usage
	Journal  TierJournal
	Ledger   CarryLedger
	Interval time.Duration
	Timeout  time.Duration
	After    time.Duration
	PerHour  int
	Logger   *slog.Logger
}

// NewCarrier returns the carrier of u's gateway with its times: a run every 15 seconds, 30 seconds to
// send, 60 until it settles, and four carry-overs an hour.
func NewCarrier(u *Usage, j TierJournal, ledger CarryLedger, log *slog.Logger) *Carrier {
	return &Carrier{
		Usage: u, Journal: j, Ledger: ledger, Interval: 15 * time.Second, Timeout: 30 * time.Second, After: time.Minute,
		PerHour: 4, Logger: log,
	}
}

var _ manager.LeaderElectionRunnable = (*Carrier)(nil)

// NeedLeaderElection reports that the carry-over runs on the leader only.
func (*Carrier) NeedLeaderElection() bool { return true }

// Start runs at once and then every Interval until ctx ends. It refuses an After that is not longer than
// Timeout, since another leader could then settle a carry-over that is still to be sent.
func (c *Carrier) Start(ctx context.Context) error {
	if c.After <= c.Timeout {
		return fmt.Errorf("budgets: carry-overs may be sent for %s but are settled after %s", c.Timeout, c.After)
	}

	t := time.NewTicker(c.Interval)
	defer t.Stop()

	for {
		if err := c.RunOnce(ctx); err != nil && ctx.Err() == nil {
			c.Logger.ErrorContext(ctx, "carry-over between budget tiers", "error", err)
		}

		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

type carryRun struct {
	*Carrier

	counters counterReader
	month    string
	dims     []Dimension
	cfg      *ratelimit.Config
}

// RunOnce settles the carry-overs without an outcome and carries over what the counters of the tiers
// lack.
func (c *Carrier) RunOnce(ctx context.Context) error {
	now := c.Usage.now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	if now.Sub(month) < monthEdge || month.AddDate(0, 1, 0).Sub(now) <= monthEdge {
		return nil
	}

	d, err := c.Usage.Discovery(ctx)
	if err != nil {
		return err
	}

	dims := d.PerTier()
	if len(dims) == 0 {
		return nil
	}

	gateway := c.Usage.settings.Gateway

	unsettled, err := c.Ledger.Unsettled(ctx, gateway, month.Format("2006-01"), c.After)
	if err != nil {
		return err
	}

	changes, err := c.Journal.TierChanges(ctx, gateway, month)
	if err != nil || len(changes)+len(unsettled) == 0 {
		return err
	}

	v, _, err := c.Usage.view(ctx, month)
	if err != nil {
		return err
	}

	r := carryRun{
		Carrier: c, counters: counterReader{service: c.Usage.counterService(d), domain: v.domain, addrs: v.addrs},
		month: month.Format("2006-01"), dims: dims, cfg: v.cfg,
	}

	var errs []error

	for _, x := range unsettled {
		errs = append(errs, r.settle(ctx, x))
	}

	due, err := r.due(ctx, changes)
	errs = append(errs, err)

	for _, w := range due {
		if ctx.Err() != nil {
			break
		}

		errs = append(errs, r.carry(ctx, w))
	}

	return errors.Join(errs...)
}

type carryWork struct {
	dim    Dimension
	person string
	tier   string
	tiers  []string
}

func (w carryWork) entries() [][]ratelimit.Entry {
	out := make([][]ratelimit.Entry, 0, len(w.tiers))
	for _, tier := range w.tiers {
		out = append(out, w.dim.tierEntries(tier, w.person))
	}

	return out
}

func (w carryWork) counters(units []int64) map[string]int64 {
	out := make(map[string]int64, len(w.tiers))
	for i, tier := range w.tiers {
		out[tier] = units[i]
	}

	return out
}

func (w carryWork) raised(list []Raised) (applied, possible int64) {
	for _, x := range list {
		if i := w.dim.Person(); slices.Equal(x.Descriptor, w.dim.Names()) && i < len(x.Values) && x.Values[i] == w.person {
			applied, possible = applied+x.Applied, possible+x.Possible
		}
	}

	return applied, possible
}

func (w carryWork) size(st CarryState, counters map[string]int64, before, after []Raised) CarrySize {
	counter, whole := counters[w.tier], int64(0)

	for tier, n := range counters {
		whole += n - st.Carried[tier]
	}

	applied, _ := w.raised(before)
	_, possible := w.raised(after)

	out := CarrySize{Units: CarryOf(w.tier, counters, st.Carried), Counter: counter, Total: whole + applied}

	for _, tier := range w.tiers {
		if counters[tier] > 0 {
			out.Tiers = append(out.Tiers, tier)
		}
	}

	if len(st.Carried) > 0 && whole+possible < st.Total {
		out.Lost, out.Total = true, counter+applied

		return out
	}

	out.Units = max(out.Units, -counter)

	return out
}

func (r carryRun) waits(st CarryState) bool {
	n := len(st.Times)

	return r.PerHour > 0 && n >= r.PerHour && r.Usage.now().Sub(st.Times[n-r.PerHour]) < time.Hour
}

func (r carryRun) work(changes []journal.TierChange, states map[string]CarryState) []carryWork {
	var out []carryWork

	for _, dim := range r.dims {
		i := slices.IndexFunc(dim.Entries, func(e Entry) bool { return e.Field == Tier })
		sized := r.cfg.Values(dim.tierEntries("", "")[:i], dim.Entries[i].Name)

		for _, change := range changes {
			if _, ok := r.cfg.Lookup(dim.tierEntries(change.Tier, change.Caller)); !ok {
				continue
			}

			st := states[carryKey(dim.Names(), change.Caller)]
			if r.waits(st) {
				continue
			}

			w := carryWork{
				dim: dim, person: change.Caller, tier: change.Tier,
				tiers: slices.Concat([]string{change.Tier}, change.Tiers, sized, st.Tiers, slices.Collect(maps.Keys(st.Carried))),
			}

			slices.Sort(w.tiers)
			w.tiers = slices.Compact(w.tiers)
			out = append(out, w)
		}
	}

	return out
}

func carryKey(descriptor []string, person string) string {
	return DimensionID(descriptor) + "\x1e" + person
}

func (r carryRun) due(ctx context.Context, changes []journal.TierChange) ([]carryWork, error) {
	if len(changes) == 0 {
		return nil, nil
	}

	states, err := r.Ledger.States(ctx, r.Usage.settings.Gateway, r.month)
	if err != nil {
		return nil, err
	}

	work := r.work(changes, states)

	var entries [][]ratelimit.Entry
	for _, w := range work {
		entries = append(entries, w.entries()...)
	}

	if len(entries) == 0 {
		return nil, nil
	}

	units, _, err := r.counters.read(ctx, entries)
	if err != nil {
		return nil, err
	}

	raised, err := r.Ledger.Raised(ctx, r.Usage.settings.Gateway, r.month)
	if err != nil {
		return nil, err
	}

	var due []carryWork

	for _, w := range work {
		size := w.size(states[carryKey(w.dim.Names(), w.person)], w.counters(units), raised, raised)
		if size.Units != 0 || size.Lost {
			due = append(due, w)
		}

		units = units[len(w.tiers):]
	}

	return due, nil
}

// ErrCountersLost is the cause of a carry-over that was not sent because the person's counters stand
// lower than their use and their raises of the month explain.
var ErrCountersLost = errors.New("the rate limit service lost counters of this person; nothing is carried over from before")

func (r carryRun) carry(ctx context.Context, w carryWork) error {
	target := w.dim.tierEntries(w.tier, w.person)
	x := CarryOver{
		Gateway: r.Usage.settings.Gateway, Month: r.month, Descriptor: w.dim.Names(), Values: valuesIn(target), Person: w.person, Tier: w.tier,
	}

	send, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.Timeout)
	defer cancel()

	var (
		addr string
		from []string
	)

	x, ok, err := r.Ledger.Begin(ctx, x, func(ctx context.Context, st CarryState, raised func(context.Context) ([]Raised, error)) (CarrySize, error) {
		before, err := raised(ctx)
		if err != nil {
			return CarrySize{}, err
		}

		ask, cancel := context.WithTimeout(ctx, AskWithin)
		defer cancel()

		units, at, err := r.counters.read(ask, w.entries())
		if err != nil {
			return CarrySize{}, err
		}

		after, err := raised(ctx)
		if err != nil {
			return CarrySize{}, err
		}

		counters := w.counters(units)
		addr = at

		for _, tier := range w.tiers {
			if tier != w.tier && counters[tier] != st.Carried[tier] {
				from = append(from, tier)
			}
		}

		return w.size(st, counters, before, after), nil
	})
	if err != nil || !ok {
		return err
	}

	x.Reason = reasonOf(x, from)
	state, cause := r.send(send, addr, x, ratelimit.Descriptor{Entries: target})

	return r.finish(send, x, state, cause)
}

func reasonOf(x CarryOver, from []string) string {
	where := "another tier"
	if len(from) > 0 {
		where = "tier " + strings.Join(from, ", ")
	}

	if x.Units < 0 {
		return fmt.Sprintf("credited in %s, counts in tier %s too", where, x.Tier)
	}

	return fmt.Sprintf("used in %s, counts in tier %s too", where, x.Tier)
}

func (r carryRun) send(ctx context.Context, addr string, x CarryOver, d ratelimit.Descriptor) (RaiseState, error) {
	if r.Usage.now().UTC().Format("2006-01") != x.Month {
		return RaiseFailed, ErrMonthChanged
	}

	var (
		a   ratelimit.Answer
		err error
	)

	if x.Units > 0 {
		a, err = r.counters.service.Debit(ctx, addr, r.counters.domain, d, uint64(x.Units))
	} else {
		a, err = r.counters.service.Credit(ctx, addr, r.counters.domain, d, uint64(-x.Units))
	}

	if err != nil {
		return RaiseUnknown, err
	}

	if _, ok := a.Counter(); !ok {
		return RaiseFailed, ErrNoCounter
	}

	return RaiseApplied, nil
}

func (r carryRun) finish(ctx context.Context, x CarryOver, state RaiseState, cause error) error {
	ok, err := r.Ledger.Finish(ctx, x, state, cause)
	if err != nil || !ok {
		return err
	}

	level := slog.LevelInfo
	if state != RaiseApplied {
		level = slog.LevelWarn
	}

	r.Logger.Log(ctx, level, "carried over between budget tiers", "gateway", x.Gateway, "carry_over", x.ID,
		"budget", strings.Join(x.Descriptor, "/"), "tier", x.Tier, "units", x.Units, "state", string(state), "error", cause)

	return nil
}

// ErrNotTaken is the cause of a carry-over whose counter stands too low to hold it.
var ErrNotTaken = errors.New("the counter shows that the rate limit service did not take it")

func (r carryRun) settle(ctx context.Context, x CarryOver) error {
	i := slices.IndexFunc(r.dims, func(d Dimension) bool { return slices.Equal(d.Names(), x.Descriptor) })
	if i < 0 {
		return nil
	}

	target := r.dims[i].tierEntries(x.Tier, x.Person)
	x.Values = valuesIn(target)
	x.Reason = reasonOf(x, nil)

	if x.Month != r.month {
		return r.finish(ctx, x, RaiseUnknown, ErrStopped)
	}

	units, _, err := r.counters.read(ctx, [][]ratelimit.Entry{target})
	if err != nil {
		return err
	}

	applied, possible, err := r.Ledger.CreditedSince(ctx, x)
	if err != nil {
		return err
	}

	if !taken(x, units[0], applied, possible) {
		return r.finish(ctx, x, RaiseFailed, ErrNotTaken)
	}

	return r.finish(ctx, x, RaiseApplied, nil)
}

func taken(x CarryOver, counter, applied, possible int64) bool {
	if x.Units > 0 {
		return counter+possible >= x.Counter+x.Units
	}

	return counter+applied != x.Counter
}

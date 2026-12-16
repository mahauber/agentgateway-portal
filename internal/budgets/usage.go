package budgets

import (
	"context"
	"fmt"
	"math/big"
	"slices"
	"sync"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

// Journal is what the usage of budgets reads from the journal; *journal.Store is one.
type Journal interface {
	CallerFacts(ctx context.Context, gateway string, month time.Time, callers []string) (map[string]journal.CallerFacts, error)
	BudgetSpend(ctx context.Context, gateway string, month time.Time, filters []journal.SpendFilter) ([]journal.Spend, error)
}

// Usage tells what the budgets of one gateway allow in the current month: the amounts of the
// configuration the portal rendered last, against the journal.
type Usage struct {
	settings Settings
	policies client.Reader
	reader   client.Reader
	journal  Journal
	now      func() time.Time

	mu        sync.Mutex
	found     Discovery
	foundAt   time.Time
	foundOnce bool
}

const discoveryTTL = 15 * time.Second

// NewUsage returns the usage of the budgets of s's gateway, reading the policies through policies
// and the rendered configuration through reader.
func NewUsage(s Settings, policies, reader client.Reader, j Journal) *Usage {
	return &Usage{settings: s, policies: policies, reader: reader, journal: j, now: time.Now}
}

// WithClock makes the usage take the current month from now and returns it.
func (s *Usage) WithClock(now func() time.Time) *Usage {
	s.now = now

	return s
}

// Settings returns the settings of the usage's gateway.
func (s *Usage) Settings() Settings { return s.settings }

// Discovery returns what the policies say, read at most discoveryTTL ago.
func (s *Usage) Discovery(ctx context.Context) (Discovery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.foundOnce && s.now().Sub(s.foundAt) < discoveryTTL {
		return s.found, nil
	}

	d, err := Discover(ctx, s.policies, s.settings.Policies, s.settings.Entries)
	if err != nil {
		return Discovery{}, err
	}

	s.found, s.foundAt, s.foundOnce = d, s.now(), true

	return d, nil
}

// Budget is one budget of a person, cost centre or model in a month, as the journal sees it.
type Budget struct {
	Gateway string
	// Dimension is the ID of the budget's dimension.
	Dimension string
	// Entries are the dimension's entries with the values that select the budget.
	Entries []EntryValue
	Amount  money.Units
	Used    money.Units
	// BlockedSince is the time of the newest call counted on the budget once Used reached Amount,
	// zero before.
	BlockedSince time.Time
}

// EntryValue is an entry of a budget with its value.
type EntryValue struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Field Field  `json:"field"`
	Value string `json:"value"`
}

// Percent is the share of the amount used, rounded half up; a used-up amount of zero is 100.
func (b Budget) Percent() int {
	if b.Amount == 0 {
		return 100
	}

	return money.Percent(b.Used, b.Amount)
}

// Remaining is what the budget still allows, never below zero.
func (b Budget) Remaining() money.Units { return max(b.Amount-b.Used, 0) }

type view struct {
	month time.Time
	dims  []Dimension
	cfg   *ratelimit.Config
}

func (s *Usage) view(ctx context.Context, month time.Time) (view, bool, error) {
	now := s.now().UTC()
	if !month.Equal(time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)) {
		return view{}, false, nil
	}

	d, err := s.Discovery(ctx)
	if err != nil {
		return view{}, false, err
	}

	data, _, err := ReadRendered(ctx, s.reader, s.settings.RateLimit)
	if err != nil {
		return view{}, false, err
	}

	cfg, err := ratelimit.Parse(data)
	if err != nil {
		return view{}, false, fmt.Errorf("budgets: the rendered configuration: %w", err)
	}

	return view{month: month, dims: d.Dimensions, cfg: cfg}, true, nil
}

type candidate struct {
	key    string
	budget Budget
	filter journal.SpendFilter
}

// PersonBudgets returns the budgets of each caller, a person's or machine's subject, in the month
// that starts at month: one per dimension with the entry of the person whose other entries are a
// cost centre or a tier, with the caller's newest cost centre and tier of the month, where an amount
// applies. A tier counts only for the amount: the budget's use is the caller's spend in its cost
// centre, or in all.
func (s *Usage) PersonBudgets(ctx context.Context, month time.Time, callers []string) (map[string][]Budget, error) {
	v, ok, err := s.view(ctx, month)
	if err != nil || !ok || len(callers) == 0 {
		return map[string][]Budget{}, err
	}

	facts, err := s.journal.CallerFacts(ctx, s.settings.Gateway, month, callers)
	if err != nil {
		return nil, err
	}

	var cands []candidate

	for _, caller := range callers {
		for _, dim := range v.dims {
			if c, ok := s.personCandidate(v, dim, caller, facts[caller]); ok {
				cands = append(cands, c)
			}
		}
	}

	return s.finish(ctx, month, cands)
}

func (s *Usage) personCandidate(v view, dim Dimension, caller string, f journal.CallerFacts) (candidate, bool) {
	if dim.Person() < 0 {
		return candidate{}, false
	}

	filter := journal.SpendFilter{Caller: caller}
	values := make([]string, 0, len(dim.Entries))

	for _, e := range dim.Entries {
		var value string

		switch e.Field {
		case Caller:
			value = caller
		case CostCenter:
			value, filter.CostCenter = f.CostCenter, f.CostCenter
		case Tier:
			value = f.Tier
		case Model, Organisation:
		}

		if value == "" {
			return candidate{}, false
		}

		values = append(values, value)
	}

	return s.candidate(v, dim, caller, values, filter)
}

// SingleBudgets returns the budgets of each value of field, a cost centre or a model, in the month
// that starts at month: one per dimension whose only entry is that field, where an amount applies.
func (s *Usage) SingleBudgets(ctx context.Context, month time.Time, field Field, values []string) (map[string][]Budget, error) {
	v, ok, err := s.view(ctx, month)
	if err != nil || !ok || len(values) == 0 {
		return map[string][]Budget{}, err
	}

	var cands []candidate

	for _, dim := range v.dims {
		if len(dim.Entries) != 1 || dim.Entries[0].Field != field {
			continue
		}

		for _, value := range values {
			filter := journal.SpendFilter{CostCenter: value}
			if field == Model {
				filter = journal.SpendFilter{Model: value}
			}

			if c, ok := s.candidate(v, dim, value, []string{value}, filter); ok {
				cands = append(cands, c)
			}
		}
	}

	return s.finish(ctx, month, cands)
}

func (s *Usage) candidate(v view, dim Dimension, key string, values []string, filter journal.SpendFilter) (candidate, bool) {
	entries := make([]ratelimit.Entry, 0, len(values))
	shown := make([]EntryValue, 0, len(values))

	for i, v := range values {
		e := dim.Entries[i]
		entries = append(entries, ratelimit.Entry{Key: e.Name, Value: v})
		shown = append(shown, EntryValue{Name: e.Name, Label: e.Label, Field: e.Field, Value: v})
	}

	units, ok := v.cfg.Lookup(entries)
	if !ok {
		return candidate{}, false
	}

	amount, err := s.Euro(int64(units))
	if err != nil {
		return candidate{}, false
	}

	return candidate{key: key, filter: filter, budget: Budget{
		Gateway: s.settings.Gateway, Dimension: dim.ID(), Entries: shown, Amount: amount,
	}}, true
}

func (s *Usage) finish(ctx context.Context, month time.Time, cands []candidate) (map[string][]Budget, error) {
	out := map[string][]Budget{}
	if len(cands) == 0 {
		return out, nil
	}

	filters := make([]journal.SpendFilter, 0, len(cands))
	for _, c := range cands {
		filters = append(filters, c.filter)
	}

	spend, err := s.journal.BudgetSpend(ctx, s.settings.Gateway, month, filters)
	if err != nil {
		return nil, err
	}

	for i, c := range cands {
		b := c.budget
		b.Used = spend[i].Cost

		if b.Used >= b.Amount {
			b.BlockedSince = spend[i].LastCall
		}

		out[c.key] = append(out[c.key], b)
	}

	for k := range out {
		slices.SortStableFunc(out[k], func(a, b Budget) int { return b.Percent() - a.Percent() })
	}

	return out, nil
}

// Euro converts budget units into an amount of money.
func (s *Usage) Euro(units int64) (money.Units, error) {
	m, err := money.FromRat(big.NewRat(units, s.settings.UnitsPerEuro))
	if err != nil {
		return 0, fmt.Errorf("budgets: %d units: %w", units, err)
	}

	return m, nil
}

// OrganisationBudget returns the organisation-wide budget in the month that starts at month: every
// call of the gateway counts on it. It reports false when the gateway has none with an amount.
func (s *Usage) OrganisationBudget(ctx context.Context, month time.Time) (Budget, bool, error) {
	v, ok, err := s.view(ctx, month)
	if err != nil || !ok {
		return Budget{}, false, err
	}

	for _, dim := range v.dims {
		if !dim.Organisation() {
			continue
		}

		units, ok := v.cfg.Lookup(Probe(dim.Names(), nil))
		if !ok {
			continue
		}

		amount, err := s.Euro(int64(units))
		if err != nil {
			return Budget{}, false, err
		}

		spend, err := s.journal.BudgetSpend(ctx, s.settings.Gateway, month, []journal.SpendFilter{{}})
		if err != nil {
			return Budget{}, false, err
		}

		b := Budget{
			Gateway: s.settings.Gateway, Dimension: dim.ID(), Amount: amount, Used: spend[0].Cost,
			Entries: []EntryValue{{Name: dim.Entries[0].Name, Label: dim.Entries[0].Label, Field: Organisation}},
		}
		if b.Used >= b.Amount {
			b.BlockedSince = spend[0].LastCall
		}

		return b, true, nil
	}

	return Budget{}, false, nil
}

// JSON is a budget as the API shows it.
type JSON struct {
	Gateway      string       `json:"gateway"`
	Dimension    string       `json:"dimension"`
	Entries      []EntryValue `json:"entries"`
	Amount       money.Units  `json:"amount"`
	Used         money.Units  `json:"used"`
	Remaining    money.Units  `json:"remaining"`
	Percent      int          `json:"percent"`
	BlockedSince *time.Time   `json:"blocked_since"`
}

// JSON returns b as the API shows it.
func (b Budget) JSON() JSON {
	out := JSON{
		Gateway: b.Gateway, Dimension: b.Dimension, Entries: b.Entries, Amount: b.Amount, Used: b.Used,
		Remaining: b.Remaining(), Percent: b.Percent(),
	}

	if !b.BlockedSince.IsZero() {
		at := b.BlockedSince.UTC()
		out.BlockedSince = &at
	}

	return out
}

// Of returns the budgets of each key across services, in the order of services, as the API shows
// them: of people and machines by subject for field Caller, else of cost centres or models.
func Of(ctx context.Context, services []*Usage, month time.Time, field Field, keys []string) (map[string][]JSON, error) {
	out := map[string][]JSON{}

	for _, s := range services {
		var (
			found map[string][]Budget
			err   error
		)

		if field == Caller {
			found, err = s.PersonBudgets(ctx, month, keys)
		} else {
			found, err = s.SingleBudgets(ctx, month, field, keys)
		}

		if err != nil {
			return nil, fmt.Errorf("budgets of gateway %s: %w", s.settings.Gateway, err)
		}

		for k, list := range found {
			for _, b := range list {
				out[k] = append(out[k], b.JSON())
			}
		}
	}

	return out, nil
}

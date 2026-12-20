package budgets

import (
	"context"
	"errors"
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

// Journal is what the usage of budgets reads from the journal: the cost centre of a person's
// newest call; *journal.Store is one.
type Journal interface {
	CallerFacts(ctx context.Context, gateway string, month time.Time, callers []string) (map[string]journal.CallerFacts, error)
}

// Usage tells what the budgets of one gateway allow in the current month: their amounts and use
// as the rate limit service counts them, asked without counting.
type Usage struct {
	settings Settings
	policies client.Reader
	reader   client.Reader
	journal  Journal
	service  RateLimitClient
	now      func() time.Time

	mu        sync.Mutex
	found     Discovery
	foundAt   time.Time
	foundOnce bool
}

const discoveryTTL = 15 * time.Second

// NewUsage returns the usage of the budgets of s's gateway, reading the policies through policies
// and the rendered configuration through reader, and asking service, nil for the address of
// s.RateLimit or of the policies' backendRef.
func NewUsage(s Settings, policies, reader client.Reader, j Journal, service RateLimitClient) *Usage {
	return &Usage{settings: s, policies: policies, reader: reader, journal: j, service: service, now: time.Now}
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

// Budget is one counter of a budget in the current month as the rate limit service answers it.
type Budget struct {
	Gateway string
	// Dimension is the ID of the budget's dimension.
	Dimension string
	// Entries are the dimension's entries with the values of the counter.
	Entries []EntryValue
	Amount  money.Units
	Used    money.Units
	// UsedUp reports that the service refuses calls on the counter.
	UsedUp bool
}

// EntryValue is an entry of a budget with its value.
type EntryValue struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Field Field  `json:"field"`
	Value string `json:"value"`
}

// Percent is the share of the amount used, rounded half up; a used-up counter of no amount is 100.
func (b Budget) Percent() int {
	if b.Amount == 0 {
		return 100
	}

	return money.Percent(b.Used, b.Amount)
}

// Remaining is what the budget still allows, never below zero.
func (b Budget) Remaining() money.Units { return max(b.Amount-b.Used, 0) }

// AskWithin is how long a page waits for the rate limit service's answers about budgets before it
// shows them as not available.
const AskWithin = time.Second

// ErrUnavailable is returned when the rate limit service does not answer.
var ErrUnavailable = errors.New("the rate limit service does not answer")

type view struct {
	dims    []Dimension
	cfg     *ratelimit.Config
	domain  string
	service RateLimitClient
	addr    string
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

	svc := s.service
	if svc == nil {
		svc = serviceOf(s.settings, d)
	}

	addrs, err := svc.Addresses(ctx)
	if err != nil || len(addrs) == 0 {
		return view{}, false, errors.Join(ErrUnavailable, err)
	}

	return view{dims: d.Dimensions, cfg: cfg, domain: d.Domain, service: svc, addr: addrs[0]}, true, nil
}

// PersonBudgets returns the budgets of a person or machine by subject in the month that starts at
// month, as PeopleBudgets does.
func (s *Usage) PersonBudgets(ctx context.Context, month time.Time, subject string) ([]Budget, error) {
	found, err := s.PeopleBudgets(ctx, month, []string{subject})

	return found[subject], err
}

// PeopleBudgets returns the budgets of people or machines by subject in the month that starts at
// month, the current month only, asked in as few requests as the service allows: for each
// dimension with the entry of the person whose other entries are a cost centre or a tier, the
// counter of each tier of the configuration that the person has used this month, with the cost
// centre of the person's newest call. A person without use of a tier this month has no budget of
// that dimension.
func (s *Usage) PeopleBudgets(ctx context.Context, month time.Time, subjects []string) (map[string][]Budget, error) {
	out := map[string][]Budget{}

	v, ok, err := s.view(ctx, month)
	if err != nil || !ok || len(subjects) == 0 {
		return out, err
	}

	facts, err := s.journal.CallerFacts(ctx, s.settings.Gateway, month, subjects)
	if err != nil {
		return nil, err
	}

	qs, who := peopleQuestions(v, subjects, facts)

	answers, err := s.askAll(ctx, v, qs)
	if err != nil {
		return nil, err
	}

	for i, b := range answers {
		if b != nil && (b.Used > 0 || b.UsedUp || !hasTier(qs[i].dim)) {
			out[who[i]] = append(out[who[i]], *b)
		}
	}

	for _, list := range out {
		sortBudgets(list)
	}

	return out, nil
}

func peopleQuestions(v view, subjects []string, facts map[string]journal.CallerFacts) ([]question, []string) {
	var (
		qs  []question
		who []string
	)

	for _, subject := range subjects {
		for _, dim := range v.dims {
			for _, p := range personPaths(v, dim, subject, facts[subject].CostCenter) {
				qs = append(qs, question{dim: dim, entries: p})
				who = append(who, subject)
			}
		}
	}

	return qs, who
}

func personPaths(v view, dim Dimension, subject, costCenter string) [][]ratelimit.Entry {
	if dim.Person() < 0 {
		return nil
	}

	paths := [][]ratelimit.Entry{{}}

	for _, e := range dim.Entries {
		var next [][]ratelimit.Entry

		for _, p := range paths {
			for _, value := range valuesOf(v, e, p, subject, costCenter) {
				next = append(next, append(slices.Clone(p), ratelimit.Entry{Key: e.Name, Value: value}))
			}
		}

		paths = next
	}

	return paths
}

func valuesOf(v view, e Entry, path []ratelimit.Entry, subject, costCenter string) []string {
	switch e.Field {
	case Caller:
		return []string{subject}
	case CostCenter:
		if costCenter == "" {
			return nil
		}

		return []string{costCenter}
	case Tier:
		return v.cfg.Values(path, e.Name)
	case Organisation:
		if e.Value == "" {
			return nil
		}

		return []string{e.Value}
	case Model:
	}

	return nil
}

func hasTier(dim Dimension) bool {
	return slices.ContainsFunc(dim.Entries, func(e Entry) bool { return e.Field == Tier })
}

// SingleBudgets returns the counters of each value of field, a cost centre or a model, in the month
// that starts at month, the current month only: one per dimension whose only entry is that field,
// where an amount applies, asked in as few requests as the service allows.
func (s *Usage) SingleBudgets(ctx context.Context, month time.Time, field Field, values []string) (map[string][]Budget, error) {
	v, ok, err := s.view(ctx, month)
	if err != nil || !ok || len(values) == 0 {
		return map[string][]Budget{}, err
	}

	var qs []question

	for _, dim := range v.dims {
		if len(dim.Entries) != 1 || dim.Entries[0].Field != field {
			continue
		}

		for _, value := range values {
			qs = append(qs, question{dim: dim, entries: []ratelimit.Entry{{Key: dim.Entries[0].Name, Value: value}}})
		}
	}

	answers, err := s.askAll(ctx, v, qs)
	if err != nil {
		return nil, err
	}

	out := map[string][]Budget{}

	for i, b := range answers {
		if b != nil {
			value := qs[i].entries[0].Value
			out[value] = append(out[value], *b)
		}
	}

	return out, nil
}

// OrganisationBudget returns the counter of the organisation-wide budget in the month that starts
// at month, the current month only. It reports false when the gateway has none with an amount.
func (s *Usage) OrganisationBudget(ctx context.Context, month time.Time) (Budget, bool, error) {
	v, ok, err := s.view(ctx, month)
	if err != nil || !ok {
		return Budget{}, false, err
	}

	for _, dim := range v.dims {
		if !dim.Organisation() || dim.Entries[0].Value == "" {
			continue
		}

		answers, err := s.askAll(ctx, v, []question{{dim: dim, entries: []ratelimit.Entry{{Key: dim.Entries[0].Name, Value: dim.Entries[0].Value}}}})
		if err != nil || answers[0] == nil {
			return Budget{}, false, err
		}

		return *answers[0], true, nil
	}

	return Budget{}, false, nil
}

type question struct {
	dim     Dimension
	entries []ratelimit.Entry
}

func (s *Usage) askAll(ctx context.Context, v view, qs []question) ([]*Budget, error) {
	if len(qs) == 0 {
		return nil, nil
	}

	descriptors := make([][]ratelimit.Entry, 0, len(qs))
	for _, q := range qs {
		descriptors = append(descriptors, q.entries)
	}

	answers, err := v.service.CheckMany(ctx, v.addr, v.domain, descriptors)
	if err != nil {
		return nil, errors.Join(ErrUnavailable, err)
	}

	if len(answers) != len(qs) {
		return nil, errors.Join(ErrUnavailable, errors.New("an answer for each descriptor is missing"))
	}

	out := make([]*Budget, len(qs))

	for i, q := range qs {
		b, ok, err := s.budgetOf(q, answers[i])
		if err != nil {
			return nil, err
		}

		if ok {
			out[i] = &b
		}
	}

	return out, nil
}

func (s *Usage) budgetOf(q question, a ratelimit.Answer) (Budget, bool, error) {
	if a.Limit == nil || !a.Monthly {
		return Budget{}, false, nil
	}

	amount, err := s.Euro(int64(*a.Limit))
	if err != nil {
		return Budget{}, false, err
	}

	left, err := s.Euro(int64(a.Remaining))
	if err != nil {
		return Budget{}, false, err
	}

	b := Budget{Gateway: s.settings.Gateway, Dimension: q.dim.ID(), Amount: amount, Used: amount - left, UsedUp: a.OverLimit || a.Remaining == 0}

	for i, e := range q.entries {
		d := q.dim.Entries[i]
		b.Entries = append(b.Entries, EntryValue{Name: d.Name, Label: d.Label, Field: d.Field, Value: e.Value})
	}

	return b, true, nil
}

func sortBudgets(list []Budget) {
	slices.SortStableFunc(list, func(a, b Budget) int { return b.Percent() - a.Percent() })
}

// Euro converts budget units into an amount of money.
func (s *Usage) Euro(units int64) (money.Units, error) {
	m, err := money.FromRat(big.NewRat(units, s.settings.UnitsPerEuro))
	if err != nil {
		return 0, fmt.Errorf("budgets: %d units: %w", units, err)
	}

	return m, nil
}

// JSON is a budget as the API shows it.
type JSON struct {
	Gateway   string       `json:"gateway"`
	Dimension string       `json:"dimension"`
	Entries   []EntryValue `json:"entries"`
	Amount    money.Units  `json:"amount"`
	Used      money.Units  `json:"used"`
	Remaining money.Units  `json:"remaining"`
	Percent   int          `json:"percent"`
	UsedUp    bool         `json:"used_up"`
}

// JSON returns b as the API shows it.
func (b Budget) JSON() JSON {
	return JSON{
		Gateway: b.Gateway, Dimension: b.Dimension, Entries: b.Entries, Amount: b.Amount, Used: b.Used,
		Remaining: b.Remaining(), Percent: b.Percent(), UsedUp: b.UsedUp,
	}
}

// OfPerson returns the budgets of a person or machine across services, tightest first, as the API
// shows them; it fails with ErrUnavailable when a rate limit service does not answer.
func OfPerson(ctx context.Context, services []*Usage, month time.Time, subject string) ([]JSON, error) {
	var all []Budget

	for _, s := range services {
		found, err := s.PersonBudgets(ctx, month, subject)
		if err != nil {
			return nil, fmt.Errorf("budgets of gateway %s: %w", s.settings.Gateway, err)
		}

		all = append(all, found...)
	}

	return jsonOf(all), nil
}

// OfPeople returns the budgets of people or machines across services by subject, tightest first,
// as the API shows them, asking each service in as few requests as it allows.
func OfPeople(ctx context.Context, services []*Usage, month time.Time, subjects []string) (map[string][]JSON, error) {
	all := map[string][]Budget{}

	for _, s := range services {
		found, err := s.PeopleBudgets(ctx, month, subjects)
		if err != nil {
			return nil, fmt.Errorf("budgets of gateway %s: %w", s.settings.Gateway, err)
		}

		for subject, list := range found {
			all[subject] = append(all[subject], list...)
		}
	}

	out := make(map[string][]JSON, len(all))
	for subject, list := range all {
		out[subject] = jsonOf(list)
	}

	return out, nil
}

// OfValues returns the budgets of cost centres or models across services by value, as the API
// shows them.
func OfValues(ctx context.Context, services []*Usage, month time.Time, field Field, values []string) (map[string][]JSON, error) {
	out := map[string][]JSON{}

	for _, s := range services {
		found, err := s.SingleBudgets(ctx, month, field, values)
		if err != nil {
			return nil, fmt.Errorf("budgets of gateway %s: %w", s.settings.Gateway, err)
		}

		for k, list := range found {
			out[k] = append(out[k], jsonOf(list)...)
		}
	}

	return out, nil
}

func jsonOf(list []Budget) []JSON {
	sortBudgets(list)

	out := make([]JSON, 0, len(list))
	for _, b := range list {
		out = append(out, b.JSON())
	}

	return out
}

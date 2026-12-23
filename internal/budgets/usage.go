package budgets

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

// Journal is what the usage of budgets reads from the journal: the cost centre of a person's
// newest call, and the cost centres and models of a month's calls; *journal.Store is one.
type Journal interface {
	CallerFacts(ctx context.Context, gateway string, month time.Time, callers []string) (map[string]journal.CallerFacts, error)
	MonthCostCenters(ctx context.Context, gateway string, month time.Time) ([]string, error)
	MonthModels(ctx context.Context, gateway string, month time.Time) ([]string, error)
}

// Usage tells what the budgets of one gateway allow in the current month: their amounts and use
// as the rate limit service counts them, asked without counting.
type Usage struct {
	settings Settings
	policies client.Reader
	reader   client.Reader
	journal  Journal
	service  RateLimitClient
	credit   CreditService
	carried  CarryReader
	counters CounterService
	now      func() time.Time

	discovery cached[Discovery]
	rendered  cached[serviceView]
}

const cacheTTL = 15 * time.Second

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

func (s *Usage) clock() time.Time { return s.now() }

// Discovery returns what the policies say, read at most 15 seconds ago. One read runs at a time;
// a caller whose context ends while it runs returns at once.
func (s *Usage) Discovery(ctx context.Context) (Discovery, error) {
	return s.discovery.get(ctx, s.clock, cacheTTL, func(ctx context.Context) (Discovery, error) {
		return Discover(ctx, s.policies, s.settings.Policies, s.settings.Entries, s.settings.PersonClaim)
	})
}

// Budget is one counter of a budget in the current month as the rate limit service answers it.
type Budget struct {
	Gateway string
	// Dimension is the ID of the budget's dimension.
	Dimension string
	// Entries are the dimension's entries with the values of the counter.
	Entries []EntryValue
	Amount  money.Units
	// Used is at most Amount, but beyond it with Carried.
	Used money.Units
	// Carried is what the person used in other tiers of the budget this month and Used holds too,
	// before credits.
	Carried money.Units
	// UsedUp reports that the service refuses calls on the counter.
	UsedUp bool

	overLimit bool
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

type serviceView struct {
	cfg     *ratelimit.Config
	service RateLimitClient
	addrs   []string
}

type view struct {
	dims    []Dimension
	cfg     *ratelimit.Config
	domain  string
	service RateLimitClient
	addrs   []string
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

	sv, err := s.rendered.get(ctx, s.clock, cacheTTL, func(ctx context.Context) (serviceView, error) {
		return s.loadServiceView(ctx, d)
	})
	if err != nil {
		return view{}, false, errors.Join(ErrUnavailable, err)
	}

	return view{dims: d.Dimensions, cfg: sv.cfg, domain: d.Domain, service: sv.service, addrs: sv.addrs}, true, nil
}

func (s *Usage) loadServiceView(ctx context.Context, d Discovery) (serviceView, error) {
	data, _, err := ReadRendered(ctx, s.reader, s.settings.RateLimit)
	if err != nil {
		return serviceView{}, err
	}

	cfg, err := ratelimit.Parse(data)
	if err != nil {
		return serviceView{}, fmt.Errorf("budgets: the rendered configuration: %w", err)
	}

	svc := s.service
	if svc == nil {
		svc = serviceOf(s.settings, d)
	}

	addrs, err := svc.Addresses(ctx)
	if err == nil && len(addrs) == 0 {
		err = errors.New("the rate limit service has no address")
	}

	if err != nil {
		return serviceView{}, err
	}

	return serviceView{cfg: cfg, service: svc, addrs: addrs}, nil
}

// Query names the budgets a page asks one gateway for, in the current month.
type Query struct {
	// People are the subjects of people or machines.
	People []string
	// PotsOf is the one of People whose cost centre's pots are asked for, empty for none.
	PotsOf string
	// Values are cost centres or models by their field.
	Values map[Field][]string
	// Organisation asks for the organisation-wide budget.
	Organisation bool
}

// Answer is what a Query found.
type Answer struct {
	// People holds by subject, for each dimension with the entry of the person whose other entries
	// are a cost centre or a tier, the counter of the person's tier with the cost centre of the
	// person's newest call. The tier is that of the newest call that names one, for the dimensions
	// of Discovery.PerTier. Otherwise it is each tier of the configuration that the person has used
	// this month, and a person without use of a tier this month has no budget of that dimension.
	People map[string][]Budget
	// Pots holds the counter of each dimension whose only entry is the cost centre, where an amount
	// applies, for the cost centre of the newest call of Query.PotsOf. Everyone in the cost centre
	// counts on it.
	Pots []Budget
	// Values holds by field and value the counter of each dimension whose only entry is that field,
	// where an amount applies.
	Values map[Field]map[string][]Budget
	// Organisation is the organisation-wide budget, nil when the gateway has none with an amount.
	Organisation *Budget
}

type target struct {
	person string
	tier   string
	pot    bool
	field  Field
	value  string
	org    bool
}

// Ask answers q for the month that starts at month, the current month only, with one read of the
// journal and in as few requests to the rate limit service as it allows.
func (s *Usage) Ask(ctx context.Context, month time.Time, q Query) (Answer, error) {
	out := Answer{People: map[string][]Budget{}, Values: map[Field]map[string][]Budget{}}

	v, ok, err := s.view(ctx, month)
	if err != nil || !ok {
		return out, err
	}

	qs, targets, err := s.questions(ctx, v, month, q)
	if err != nil || len(qs) == 0 {
		return out, err
	}

	answers, err := s.askAll(ctx, v, qs)
	if err == nil {
		err = s.addCarried(ctx, v, month, qs, targets, answers)
	}

	if err != nil {
		return Answer{}, err
	}

	for i, b := range answers {
		if b != nil {
			out.add(targets[i], qs[i].dim, *b)
		}
	}

	for _, list := range out.People {
		sortBudgets(list)
	}

	return out, nil
}

func (a *Answer) add(t target, dim Dimension, b Budget) {
	switch {
	case t.org:
		a.Organisation = &b
	case t.pot:
		a.Pots = append(a.Pots, b)
	case t.person != "":
		if b.Used > 0 || b.overLimit || t.tier != "" || !hasTier(dim) {
			a.People[t.person] = append(a.People[t.person], b)
		}
	default:
		if a.Values[t.field] == nil {
			a.Values[t.field] = map[string][]Budget{}
		}

		a.Values[t.field][t.value] = append(a.Values[t.field][t.value], b)
	}
}

func (s *Usage) questions(ctx context.Context, v view, month time.Time, q Query) ([]question, []target, error) {
	qs, targets, err := s.peopleQuestions(ctx, v, month, q)
	if err != nil {
		return nil, nil, err
	}

	for _, field := range slices.Sorted(maps.Keys(q.Values)) {
		for _, single := range singleQuestions(v, field, q.Values[field]) {
			qs = append(qs, single)
			targets = append(targets, target{field: field, value: single.entries[0].Value})
		}
	}

	if q.Organisation {
		for _, dim := range v.dims {
			if dim.Organisation() && dim.Entries[0].Value != "" {
				qs = append(qs, question{dim: dim, entries: []ratelimit.Entry{{Key: dim.Entries[0].Name, Value: dim.Entries[0].Value}}})
				targets = append(targets, target{org: true})

				break
			}
		}
	}

	return qs, targets, nil
}

func singleQuestions(v view, field Field, values []string) []question {
	var qs []question

	for _, dim := range v.dims {
		if len(dim.Entries) != 1 || dim.Entries[0].Field != field {
			continue
		}

		for _, value := range uniq(values) {
			qs = append(qs, question{dim: dim, entries: []ratelimit.Entry{{Key: dim.Entries[0].Name, Value: value}}})
		}
	}

	return qs
}

func (s *Usage) peopleQuestions(ctx context.Context, v view, month time.Time, q Query) ([]question, []target, error) {
	people := uniq(q.People)
	if len(people) == 0 {
		return nil, nil, nil
	}

	facts, err := s.journal.CallerFacts(ctx, s.settings.Gateway, month, people)
	if err != nil {
		return nil, nil, err
	}

	var (
		qs      []question
		targets []target
	)

	perTier := perTierIDs(v.dims)

	for _, subject := range people {
		for _, dim := range v.dims {
			tier := ""
			if perTier[dim.ID()] {
				tier = facts[subject].Tier
			}

			if tier != "" {
				qs = append(qs, question{dim: dim, entries: dim.tierEntries(tier, subject)})
				targets = append(targets, target{person: subject, tier: tier})

				continue
			}

			for _, p := range personPaths(v, dim, subject, facts[subject].CostCenter) {
				qs = append(qs, question{dim: dim, entries: p})
				targets = append(targets, target{person: subject})
			}
		}
	}

	for _, pot := range singleQuestions(v, CostCenter, []string{facts[q.PotsOf].CostCenter}) {
		qs = append(qs, pot)
		targets = append(targets, target{pot: true})
	}

	return qs, targets, nil
}

func uniq(list []string) []string {
	out := make([]string, 0, len(list))

	for _, v := range list {
		if v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}

	return out
}

// PersonBudgets returns the budgets of a person or machine by subject in the month that starts at
// month, as Answer.People holds them.
func (s *Usage) PersonBudgets(ctx context.Context, month time.Time, subject string) ([]Budget, error) {
	found, err := s.PeopleBudgets(ctx, month, []string{subject})

	return found[subject], err
}

// PeopleBudgets returns the budgets of people or machines by subject in the month that starts at
// month, as Answer.People holds them.
func (s *Usage) PeopleBudgets(ctx context.Context, month time.Time, subjects []string) (map[string][]Budget, error) {
	a, err := s.Ask(ctx, month, Query{People: subjects})

	return a.People, err
}

// SingleBudgets returns the counters of each value of field, a cost centre or a model, in the month
// that starts at month, as Answer.Values holds them.
func (s *Usage) SingleBudgets(ctx context.Context, month time.Time, field Field, values []string) (map[string][]Budget, error) {
	a, err := s.Ask(ctx, month, Query{Values: map[Field][]string{field: values}})
	if err != nil {
		return nil, err
	}

	if a.Values[field] == nil {
		return map[string][]Budget{}, nil
	}

	return a.Values[field], nil
}

// OrganisationBudget returns the counter of the organisation-wide budget in the month that starts
// at month, the current month only. It reports false when the gateway has none with an amount.
func (s *Usage) OrganisationBudget(ctx context.Context, month time.Time) (Budget, bool, error) {
	a, err := s.Ask(ctx, month, Query{Organisation: true})
	if err != nil || a.Organisation == nil {
		return Budget{}, false, err
	}

	return *a.Organisation, true, nil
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

type question struct {
	dim     Dimension
	entries []ratelimit.Entry
}

func (s *Usage) askAll(ctx context.Context, v view, qs []question) ([]*Budget, error) {
	descriptors := make([][]ratelimit.Entry, 0, len(qs))
	for _, q := range qs {
		descriptors = append(descriptors, q.entries)
	}

	answers, err := askAny(ctx, v, descriptors)
	if err != nil {
		return nil, err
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

func perTierIDs(dims []Dimension) map[string]bool {
	out := map[string]bool{}
	for _, dim := range (Discovery{Dimensions: dims}).PerTier() {
		out[dim.ID()] = true
	}

	return out
}

func (s *Usage) addCarried(ctx context.Context, v view, month time.Time, qs []question, targets []target, answers []*Budget) error {
	var people []string

	ofTier := map[string]int{}

	for i, t := range targets {
		if t.tier != "" && answers[i] != nil {
			people = append(people, t.person)
			ofTier[carryKey(qs[i].dim.Names(), t.person)+"\x1e"+t.tier] = i
		}
	}

	if s.carried == nil || len(people) == 0 {
		return nil
	}

	sums, err := s.carried.Carried(ctx, s.settings.Gateway, month.Format("2006-01"), uniq(people))
	if err != nil {
		return err
	}

	var (
		over        []*Budget
		descriptors []ratelimit.Descriptor
	)

	for _, c := range sums {
		i, ok := ofTier[carryKey(c.Descriptor, c.Person)+"\x1e"+c.Tier]
		if !ok || c.Units <= 0 {
			continue
		}

		if answers[i].Carried, err = s.Amount(c.Units); err != nil {
			return err
		}

		if answers[i].overLimit {
			over = append(over, answers[i])
			descriptors = append(descriptors, ratelimit.Uncapped(qs[i].entries))
		}
	}

	return s.readBeyond(ctx, v, over, descriptors)
}

func (s *Usage) readBeyond(ctx context.Context, v view, over []*Budget, descriptors []ratelimit.Descriptor) error {
	if len(over) == 0 {
		return nil
	}

	d, err := s.Discovery(ctx)
	if err != nil {
		return err
	}

	units, _, err := counterReader{service: s.counterService(d), domain: v.domain, addrs: v.addrs}.read(ctx, descriptors)
	if err != nil {
		return err
	}

	for i, b := range over {
		if b.Used, err = s.Amount(units[i]); err != nil {
			return err
		}
	}

	return nil
}

func askAny(ctx context.Context, v view, descriptors [][]ratelimit.Entry) ([]ratelimit.Answer, error) {
	errs := []error{ErrUnavailable}

	for i, addr := range v.addrs {
		answers, err := askOne(ctx, v, addr, len(v.addrs)-i, descriptors)
		if err == nil {
			return answers, nil
		}

		errs = append(errs, err)
	}

	return nil, errors.Join(errs...)
}

func askOne(ctx context.Context, v view, addr string, left int, descriptors [][]ratelimit.Entry) ([]ratelimit.Answer, error) {
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(left))
		defer cancel()
	}

	answers, err := v.service.CheckMany(ctx, addr, v.domain, descriptors)
	if err != nil {
		return nil, err
	}

	if len(answers) != len(descriptors) {
		return nil, fmt.Errorf("ratelimit %s: an answer for each descriptor is missing", addr)
	}

	return answers, nil
}

func (s *Usage) budgetOf(q question, a ratelimit.Answer) (Budget, bool, error) {
	if a.Limit == nil || !a.Monthly {
		return Budget{}, false, nil
	}

	amount, err := s.Amount(int64(*a.Limit))
	if err != nil {
		return Budget{}, false, err
	}

	left, err := s.Amount(int64(a.Remaining))
	if err != nil {
		return Budget{}, false, err
	}

	b := Budget{
		Gateway: s.settings.Gateway, Dimension: q.dim.ID(), Amount: amount, Used: amount - left,
		UsedUp: a.OverLimit || a.Remaining == 0, overLimit: a.OverLimit,
	}

	for i, e := range q.entries {
		d := q.dim.Entries[i]
		b.Entries = append(b.Entries, EntryValue{Name: d.Name, Label: d.Label, Field: d.Field, Value: e.Value})
	}

	return b, true, nil
}

func sortBudgets(list []Budget) {
	slices.SortStableFunc(list, func(a, b Budget) int { return b.Percent() - a.Percent() })
}

// Amount converts budget units into an amount of money.
func (s *Usage) Amount(units int64) (money.Units, error) {
	m, err := money.FromRat(big.NewRat(units, s.settings.UnitsPerCurrencyUnit))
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
	Carried   money.Units  `json:"carried,omitzero"`
}

// JSON returns b as the API shows it.
func (b Budget) JSON() JSON {
	return JSON{
		Gateway: b.Gateway, Dimension: b.Dimension, Entries: b.Entries, Amount: b.Amount, Used: b.Used,
		Remaining: b.Remaining(), Percent: b.Percent(), UsedUp: b.UsedUp,
		Carried: min(b.Carried, b.Used),
	}
}

// AnswerJSON is what Of found across gateways, as the API shows it: the budgets of each person, the
// pots of a person's cost centre and the budgets of each value by field, tightest first, and the
// organisation budget of each gateway that has one.
type AnswerJSON struct {
	People       map[string][]JSON
	Pots         []JSON
	Values       map[Field]map[string][]JSON
	Organisation []JSON
}

// Of answers q on each service, one request to each rate limit service. When a service fails, it
// returns what the others answered with the error, ErrUnavailable when a rate limit service does
// not answer.
func Of(ctx context.Context, services []*Usage, month time.Time, q Query) (AnswerJSON, error) {
	people := map[string][]Budget{}
	values := map[Field]map[string][]Budget{}

	var (
		pots []Budget
		org  []Budget
		errs []error
	)

	for _, s := range services {
		a, err := s.Ask(ctx, month, q)
		if err != nil {
			errs = append(errs, fmt.Errorf("budgets of gateway %s: %w", s.settings.Gateway, err))

			continue
		}

		for subject, list := range a.People {
			people[subject] = append(people[subject], list...)
		}

		pots = append(pots, a.Pots...)

		for field, byValue := range a.Values {
			if values[field] == nil {
				values[field] = map[string][]Budget{}
			}

			for value, list := range byValue {
				values[field][value] = append(values[field][value], list...)
			}
		}

		if a.Organisation != nil {
			org = append(org, *a.Organisation)
		}
	}

	out := AnswerJSON{People: map[string][]JSON{}, Pots: jsonOf(pots), Values: map[Field]map[string][]JSON{}, Organisation: []JSON{}}

	for subject, list := range people {
		out.People[subject] = jsonOf(list)
	}

	for field, byValue := range values {
		out.Values[field] = map[string][]JSON{}

		for value, list := range byValue {
			out.Values[field][value] = jsonOf(list)
		}
	}

	for _, b := range org {
		out.Organisation = append(out.Organisation, b.JSON())
	}

	return out, errors.Join(errs...)
}

// OfPerson returns the budgets of a person or machine across services, tightest first, as the API
// shows them; it fails with ErrUnavailable when a rate limit service does not answer.
func OfPerson(ctx context.Context, services []*Usage, month time.Time, subject string) ([]JSON, error) {
	a, err := Of(ctx, services, month, Query{People: []string{subject}})

	return a.People[subject], err
}

// OfPeople returns the budgets of people or machines across services by subject, tightest first,
// as the API shows them.
func OfPeople(ctx context.Context, services []*Usage, month time.Time, subjects []string) (map[string][]JSON, error) {
	a, err := Of(ctx, services, month, Query{People: subjects})

	return a.People, err
}

// OfValues returns the budgets of cost centres or models across services by value, as the API
// shows them.
func OfValues(ctx context.Context, services []*Usage, month time.Time, field Field, values []string) (map[string][]JSON, error) {
	a, err := Of(ctx, services, month, Query{Values: map[Field][]string{field: values}})
	if err != nil || a.Values[field] == nil {
		return map[string][]JSON{}, err
	}

	return a.Values[field], nil
}

func jsonOf(list []Budget) []JSON {
	sortBudgets(list)

	out := make([]JSON, 0, len(list))
	for _, b := range list {
		out = append(out, b.JSON())
	}

	return out
}

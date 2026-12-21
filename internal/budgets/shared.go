package budgets

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

// Alerting says where the alerts of a budget dimension go and at which shares of an amount.
type Alerting struct {
	// Channel names the alert channel; empty is the admin channel.
	Channel string
	// Thresholds are the shares of an amount in percent at which a counter alerts; nil takes the
	// default thresholds of the alerts, empty sends none.
	Thresholds budget.Thresholds
}

// SharedFields are the fields of the budget dimensions whose one entry gives a counter that many
// callers share, besides the organisation.
var SharedFields = []Field{CostCenter, Model}

// Shared reports whether the counters of the dimension are budgets that many callers share, the
// budgets that alert: its one entry is the organisation or a field of SharedFields.
func (d Dimension) Shared() bool {
	return d.Organisation() || len(d.Entries) == 1 && slices.Contains(SharedFields, d.Entries[0].Field)
}

// AlertingOf returns the channel and the thresholds of the alerts of the dimension: those of its
// setting in s.Alerts, admin without a channel, defaults without thresholds. An empty channel or
// empty thresholds send none.
func (s Settings) AlertingOf(dimension, admin string, defaults budget.Thresholds) (string, budget.Thresholds) {
	a := s.Alerts[dimension]

	channel, thresholds := a.Channel, a.Thresholds
	if channel == "" {
		channel = admin
	}

	if thresholds == nil {
		thresholds = defaults
	}

	return channel, thresholds
}

// AlertWarnings says, in a sentence each, which names of s.Alerts no dimension of dims has and which
// name a dimension that does not alert.
func (s Settings) AlertWarnings(dims []Dimension) []string {
	var out []string

	for _, id := range slices.Sorted(maps.Keys(s.Alerts)) {
		i := slices.IndexFunc(dims, func(d Dimension) bool { return d.ID() == id })

		switch {
		case i < 0:
			out = append(out, fmt.Sprintf("The alert settings name the budget %s, which the budget policies do not have.", id))
		case !dims[i].Shared():
			out = append(out, fmt.Sprintf("The alert settings name the budget %s, which does not alert: "+
				"only the organisation's, a cost centre's and a model's budgets do.", id))
		}
	}

	return out
}

// Shared returns this month's counters of the budgets that many callers share, as the rate limit
// service counts them: the organisation-wide budget and, for each dimension whose one entry is a
// field of SharedFields, every value with an amount of its own and, when the dimension has a
// default, every value of the journal's calls through the gateway this month. It fails with
// ErrUnavailable when the rate limit service does not answer.
func (s *Usage) Shared(ctx context.Context) ([]Budget, error) {
	now := s.now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	v, _, err := s.view(ctx, month)
	if err != nil {
		return nil, err
	}

	q := Query{Organisation: true, Values: map[Field][]string{}}

	for _, dim := range v.dims {
		if !dim.Shared() || dim.Organisation() {
			continue
		}

		e := dim.Entries[0]
		q.Values[e.Field] = append(q.Values[e.Field], v.cfg.Values(nil, e.Name)...)

		if _, ok := v.cfg.Lookup([]ratelimit.Entry{{Key: e.Name}}); !ok {
			continue
		}

		called, err := s.calledValues(ctx, e.Field, month)
		if err != nil {
			return nil, err
		}

		q.Values[e.Field] = append(q.Values[e.Field], called...)
	}

	a, err := s.Ask(ctx, month, q)
	if err != nil {
		return nil, err
	}

	var out []Budget

	if a.Organisation != nil {
		out = append(out, *a.Organisation)
	}

	for _, field := range slices.Sorted(maps.Keys(a.Values)) {
		for _, value := range slices.Sorted(maps.Keys(a.Values[field])) {
			out = append(out, a.Values[field][value]...)
		}
	}

	return out, nil
}

func (s *Usage) calledValues(ctx context.Context, field Field, month time.Time) ([]string, error) {
	if field == Model {
		return s.journal.MonthModels(ctx, s.settings.Gateway, month)
	}

	return s.journal.MonthCostCenters(ctx, s.settings.Gateway, month)
}

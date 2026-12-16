package journal

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

// Dimension is what the usage view ranks: callers of one kind, cost centres or models.
type Dimension string

// The dimensions of the usage view.
const (
	ByPerson     Dimension = "person"
	ByMachine    Dimension = "machine"
	ByCostCenter Dimension = "cost_center"
	ByKey        Dimension = "virtual_key"
	ByAgent      Dimension = "agent"
	ByModel      Dimension = "model"
)

// Measure is what the usage view sorts by.
type Measure string

// The measures of the usage view.
const (
	MeasureCost     Measure = "cost"
	MeasureTokens   Measure = "tokens"
	MeasureRequests Measure = "requests"
)

// KeyRef names a virtual key of a gateway.
type KeyRef struct {
	Gateway string
	Name    string
}

// RankQuery selects the rows of the usage view: the monthly sums from the month of From to the
// month of To, both included, summed per row of By. An empty field of the filters selects every
// value; CostCenter selects one cost centre when HasCostCenter is set, the calls without one when
// it is empty. Keys, when OnlyKeys is set, keeps the calls of those keys only. Search keeps the rows
// whose cost centre, model, key name, agent namespace or the subject of a person or machine holds
// it, ignoring case, and for people and machines also those with a name that holds it. Rows are ordered by Order, the highest
// first unless Ascending, then by their identity; After continues behind a row of an earlier
// page. Limit 0 returns every row.
type RankQuery struct {
	By            Dimension
	From          time.Time
	To            time.Time
	Gateway       string
	CostCenter    string
	HasCostCenter bool
	CallerKind    usage.CallerKind
	Caller        string
	Keys          []KeyRef
	OnlyKeys      bool
	Search        string
	Order         Measure
	Ascending     bool
	After         *RankPosition
	Limit         int
}

// RankPosition is where a row stands in the order of a ranking: the value it is sorted by as a
// decimal string, then its identity.
type RankPosition struct {
	Value   string
	ID      string
	Gateway string
}

// RankRow is one row of a ranking. ID is the cost centre (empty for the calls without one), the
// model, the key's name, the agent's namespace or the subject of the person or machine; Gateway is the key's
// gateway and empty for the other dimensions. Name is the newest name the calls of a person or
// machine in the range carried, empty without one. Cost and PreviousCost are exact decimal strings,
// PreviousCost over as many months right before From. TopModel is the model the row spent most
// on, empty for models. LastCall is zero when the journal does not know it.
type RankRow struct {
	ID           string
	Gateway      string
	Name         string
	Cost         string
	Tokens       int64
	Requests     int64
	PreviousCost string
	TopModel     string
	LastCall     time.Time
}

// Position returns where r stands when sorted by m.
func (r RankRow) Position(m Measure) RankPosition {
	v := r.Cost

	switch m {
	case MeasureTokens:
		v = strconv.FormatInt(r.Tokens, 10)
	case MeasureRequests:
		v = strconv.FormatInt(r.Requests, 10)
	case MeasureCost:
	}

	return RankPosition{Value: v, ID: r.ID, Gateway: r.Gateway}
}

// Ranking is one page of rows and the totals of every row the query selects. Cost is an exact
// decimal string.
type Ranking struct {
	Rows     []RankRow
	Count    int64
	Cost     string
	Tokens   int64
	Requests int64
}

type dimension struct {
	id, gateway string
	kind        usage.CallerKind
}

const callerColumn, noGateway = "caller_id", "''"

var dimensions = map[Dimension]dimension{
	ByPerson:     {id: callerColumn, gateway: noGateway, kind: usage.Person},
	ByMachine:    {id: callerColumn, gateway: noGateway, kind: usage.Machine},
	ByCostCenter: {id: "cost_center", gateway: noGateway},
	ByKey:        {id: callerColumn, gateway: "gateway", kind: usage.VirtualKey},
	ByAgent:      {id: callerColumn, gateway: noGateway, kind: usage.Agent},
	ByModel:      {id: "model", gateway: noGateway},
}

type measure struct {
	column, cast string
}

var measures = map[Measure]measure{
	MeasureCost:     {column: "cost", cast: "::numeric"},
	MeasureTokens:   {column: "tokens", cast: "::bigint"},
	MeasureRequests: {column: "requests", cast: "::bigint"},
}

const rankSQL = `
WITH ranked AS (
    SELECT {{id}} AS id, {{gateway}} AS gw, sum(cost_eur) AS cost, sum(input_tokens + output_tokens)::bigint AS tokens,
        sum(requests)::bigint AS requests, max(last_call_at) AS last_call
    FROM journal_monthly
    WHERE {{where}}
    GROUP BY 1, 2
), total AS (
    SELECT count(*) AS n, coalesce(sum(cost), 0)::text AS cost, coalesce(sum(tokens), 0)::bigint AS tokens,
        coalesce(sum(requests), 0)::bigint AS requests
    FROM ranked
)
SELECT t.n, t.cost, t.tokens, t.requests, p.id, p.gw, p.cost::text, p.tokens, p.requests, p.last_call
FROM total t
LEFT JOIN LATERAL (
    SELECT * FROM ranked
    WHERE {{after}}
    ORDER BY {{order}}
    {{limit}}
) p ON true`

const detailsSQL = `
SELECT id, gw, sum(before)::text, (array_agg(model ORDER BY now DESC, model) FILTER (WHERE now IS NOT NULL))[1]
FROM (
    SELECT {{id}} AS id, {{gateway}} AS gw, model, sum(cost_eur) FILTER (WHERE month < $3::date) AS before,
        sum(cost_eur) FILTER (WHERE month >= $3::date) AS now
    FROM journal_monthly
    WHERE {{where}} AND {{id}} = ANY({{ids}})
    GROUP BY 1, 2, 3
) AS m
GROUP BY id, gw`

const namesSQL = `
SELECT DISTINCT ON (caller_id) caller_id, caller_name
FROM journal_monthly
WHERE caller_kind = $4 AND month >= $1::date AND month <= $2::date AND caller_name IS NOT NULL AND caller_id = ANY($3)
ORDER BY caller_id, last_call_at DESC NULLS LAST`

// Rank returns the page of the usage view that q selects, each row with its cost in the period
// before, and the totals of every row q selects. It refuses a By that is not a Dimension and an
// Order that is neither empty nor a Measure.
func (s *Store) Rank(ctx context.Context, q RankQuery) (Ranking, error) {
	r, err := s.rank(ctx, q)
	if err != nil {
		return Ranking{}, fmt.Errorf("journal: usage by %s: %w", q.By, err)
	}

	return r, nil
}

func (s *Store) rank(ctx context.Context, q RankQuery) (Ranking, error) {
	d, ok := dimensions[q.By]
	if !ok {
		return Ranking{}, fmt.Errorf("unknown dimension %q", q.By)
	}

	m, ok := measures[cmp.Or(q.Order, MeasureCost)]
	if !ok {
		return Ranking{}, fmt.Errorf("unknown order %q", q.Order)
	}

	from, to := monthOf(q.From), monthOf(q.To)
	if to < from {
		return Ranking{}, errors.New("the range ends before it starts")
	}

	out, err := s.ranked(ctx, d, m, q, from, to)
	if err != nil || len(out.Rows) == 0 {
		return out, err
	}

	if err := s.details(ctx, d, q, from, to, out.Rows); err != nil {
		return out, fmt.Errorf("previous period and top models: %w", err)
	}

	if d.named() {
		if err := s.names(ctx, d.kind, from, to, out.Rows); err != nil {
			return out, fmt.Errorf("names: %w", err)
		}
	}

	return out, nil
}

func (s *Store) ranked(ctx context.Context, d dimension, m measure, q RankQuery, from, to month) (Ranking, error) {
	query, args := rankQuery(d, m, q, from, to)

	var out Ranking

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return out, err
	}

	_, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (struct{}, error) {
		var (
			id, gw, cost     *string
			tokens, requests *int64
			last             *time.Time
		)

		if err := r.Scan(&out.Count, &out.Cost, &out.Tokens, &out.Requests, &id, &gw, &cost, &tokens, &requests, &last); err != nil {
			return struct{}{}, err
		}

		if id == nil {
			return struct{}{}, nil
		}

		row := RankRow{ID: *id, Gateway: *gw, Cost: *cost, Tokens: *tokens, Requests: *requests, PreviousCost: "0"}
		if last != nil {
			row.LastCall = last.UTC()
		}

		out.Rows = append(out.Rows, row)

		return struct{}{}, nil
	})

	return out, err
}

type sqlArgs []any

func (a *sqlArgs) add(v any) string {
	*a = append(*a, v)

	return "$" + strconv.Itoa(len(*a))
}

func filters(d dimension, q RankQuery, args *sqlArgs) []string {
	var where []string

	if d.kind != "" {
		where = append(where, "caller_kind = "+args.add(string(d.kind)))
	}

	if q.Gateway != "" {
		where = append(where, "gateway = "+args.add(q.Gateway))
	}

	if q.HasCostCenter {
		where = append(where, "cost_center = "+args.add(q.CostCenter))
	}

	if q.CallerKind != "" {
		where = append(where, "caller_kind = "+args.add(string(q.CallerKind)))
	}

	if q.Caller != "" {
		where = append(where, "caller_id = "+args.add(q.Caller))
	}

	if q.OnlyKeys {
		gateways, names := make([]string, len(q.Keys)), make([]string, len(q.Keys))
		for i, k := range q.Keys {
			gateways[i], names[i] = k.Gateway, k.Name
		}

		where = append(where, fmt.Sprintf("caller_kind = 'virtual_key' AND (gateway, caller_id) IN "+
			"(SELECT g, n FROM unnest(%s::text[], %s::text[]) AS k (g, n))", args.add(gateways), args.add(names)))
	}

	return where
}

func rankQuery(d dimension, m measure, q RankQuery, from, to month) (string, []any) {
	args := sqlArgs{from.day(), to.day()}
	where := append([]string{"month >= $1::date", "month <= $2::date"}, filters(d, q, &args)...)

	if q.Search != "" {
		s := args.add(q.Search)
		match := fmt.Sprintf("strpos(lower(%s), lower(%s)) > 0", d.id, s)

		if d.named() {
			match = fmt.Sprintf("caller_id IN (SELECT caller_id FROM journal_monthly WHERE month >= $1::date AND month <= $2::date "+
				"AND caller_kind = %[2]s AND (strpos(lower(caller_id), lower(%[1]s)) > 0 "+
				"OR strpos(lower(caller_name), lower(%[1]s)) > 0))", s, args.add(string(d.kind)))
		}

		where = append(where, match)
	}

	dir, cmp := "DESC", "<"
	if q.Ascending {
		dir, cmp = "ASC", ">"
	}

	after := "true"

	if q.After != nil {
		v := args.add(q.After.Value) + m.cast
		after = fmt.Sprintf("(%[1]s %[2]s %[3]s OR (%[1]s = %[3]s AND (id, gw) > (%[4]s, %[5]s)))",
			m.column, cmp, v, args.add(q.After.ID), args.add(q.After.Gateway))
	}

	limit := ""
	if q.Limit > 0 {
		limit = "LIMIT " + args.add(q.Limit)
	}

	query := strings.NewReplacer(
		"{{id}}", d.id, "{{gateway}}", d.gateway, "{{where}}", strings.Join(where, " AND "), "{{after}}", after,
		"{{order}}", m.column+" "+dir+", id, gw", "{{limit}}", limit,
	).Replace(rankSQL)

	return query, args
}

func (s *Store) details(ctx context.Context, d dimension, q RankQuery, from, to month, rows []RankRow) error {
	args := sqlArgs{(from - (to - from + 1)).day(), to.day(), from.day()}
	where := append([]string{"month >= $1::date", "month <= $2::date"}, filters(d, q, &args)...)

	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}

	query := strings.NewReplacer(
		"{{id}}", d.id, "{{gateway}}", d.gateway, "{{where}}", strings.Join(where, " AND "), "{{ids}}", args.add(ids),
	).Replace(detailsSQL)

	type key struct{ id, gw string }

	type detail struct {
		before string
		top    *string
	}

	found := map[key]detail{}

	rs, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return err
	}

	_, err = pgx.CollectRows(rs, func(r pgx.CollectableRow) (struct{}, error) {
		var (
			k      key
			d      detail
			before *string
		)

		err := r.Scan(&k.id, &k.gw, &before, &d.top)
		d.before = cmp.Or(deref(before), "0")
		found[k] = d

		return struct{}{}, err
	})
	if err != nil {
		return err
	}

	for i := range rows {
		d := found[key{rows[i].ID, rows[i].Gateway}]
		rows[i].PreviousCost = cmp.Or(d.before, "0")

		if q.By != ByModel {
			rows[i].TopModel = deref(d.top)
		}
	}

	return nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

func (m month) day() string {
	return m.start().Format(time.DateOnly)
}

func (d dimension) named() bool {
	return d.kind == usage.Person || d.kind == usage.Machine
}

func (s *Store) names(ctx context.Context, kind usage.CallerKind, from, to month, rows []RankRow) error {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}

	rs, err := s.pool.Query(ctx, namesSQL, from.day(), to.day(), ids, string(kind))
	if err != nil {
		return err
	}

	names := map[string]string{}

	_, err = pgx.CollectRows(rs, func(r pgx.CollectableRow) (struct{}, error) {
		var id, name string

		err := r.Scan(&id, &name)
		names[id] = name

		return struct{}{}, err
	})
	if err != nil {
		return err
	}

	for i := range rows {
		rows[i].Name = names[rows[i].ID]
	}

	return nil
}

package journal

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

// CallQuery selects single calls of the journal. From is inclusive and To exclusive; an empty
// field of the others selects every value, and Tags selects the calls whose tags hold each of its
// pairs. After continues behind a call of an earlier page.
type CallQuery struct {
	From       time.Time
	To         time.Time
	CallerKind usage.CallerKind
	Caller     string
	CostCenter string
	Model      string
	Client     string
	Gateway    string
	Tags       map[string]string
	Unpriced   bool
	Oldest     bool
	After      *CallPosition
	Limit      int
}

// CallPosition is where a call stands in the order of the call list: its time, then its request
// identity.
type CallPosition struct {
	At        time.Time
	RequestID string
}

// Call is one model call as the journal recorded it, without any content.
type Call struct {
	CallPosition

	CallerKind usage.CallerKind
	Caller     string
	CostCenter string
	Model      string
	RealModel  string
	Client     string
	Gateway    string
	Tokens     usage.Tokens
	// Cost is the exact total as a decimal string; Split its parts per direction, all empty when the
	// record carried no usable cost per direction.
	Cost     string
	Split    Split
	Unpriced bool
	// HTTPStatus is 0 when the record carried none.
	HTTPStatus  int
	Duration    time.Duration
	HasDuration bool
	// Tags is the metadata of the call's key, nil when it carried none.
	Tags map[string]string
}

const callsSQL = `
SELECT occurred_at, request_id, caller_kind, caller_id, cost_center, model, real_model, client,
    input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_eur::text, cost_input_eur::text,
    cost_output_eur::text, cost_cache_read_eur::text, cost_cache_write_eur::text,
    cost_input_eur + cost_output_eur + cost_cache_read_eur + cost_cache_write_eur = cost_eur, unpriced,
    coalesce(http_status, 0), duration_ms, gateway, tags
FROM journal_event
WHERE `

// Calls returns at most q.Limit calls that match q, the newest first, or the oldest first with
// q.Oldest; calls of the same time are ordered by request identity.
func (s *Store) Calls(ctx context.Context, q CallQuery) ([]Call, error) {
	query, args, err := callsQuery(q)
	if err != nil {
		return nil, err
	}

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("journal: calls: %w", err)
	}

	calls, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Call, error) {
		var (
			c      Call
			kind   string
			split  bool
			status int32
			took   *int32
		)

		err := r.Scan(&c.At, &c.RequestID, &kind, &c.Caller, &c.CostCenter, &c.Model, &c.RealModel, &c.Client,
			&c.Tokens.Input, &c.Tokens.Output, &c.Tokens.CacheRead, &c.Tokens.CacheWrite, &c.Cost, &c.Split.Input,
			&c.Split.Output, &c.Split.CacheRead, &c.Split.CacheWrite, &split, &c.Unpriced, &status, &took, &c.Gateway, &c.Tags)

		c.At, c.CallerKind, c.HTTPStatus = c.At.UTC(), usage.CallerKind(kind), int(status)
		if !split {
			c.Split = Split{}
		}

		if took != nil {
			c.Duration, c.HasDuration = time.Duration(*took)*time.Millisecond, true
		}

		return c, err
	})
	if err != nil {
		return nil, fmt.Errorf("journal: calls: %w", err)
	}

	return calls, nil
}

func callsQuery(q CallQuery) (string, []any, error) {
	var (
		where []string
		args  []any
	)

	arg := func(v any) string {
		args = append(args, v)

		return "$" + strconv.Itoa(len(args))
	}

	where = append(where, "occurred_at >= "+arg(q.From), "occurred_at < "+arg(q.To))

	for _, f := range []struct{ column, value string }{
		{"caller_kind", string(q.CallerKind)},
		{"caller_id", q.Caller},
		{"cost_center", q.CostCenter},
		{"model", q.Model},
		{"client", q.Client},
		{"gateway", q.Gateway},
	} {
		if f.value != "" {
			where = append(where, f.column+" = "+arg(f.value))
		}
	}

	contains, err := tagFilter(q.Tags)
	if err != nil {
		return "", nil, err
	}

	if contains != nil {
		where = append(where, "tags @> "+arg(*contains)+"::jsonb")
	}

	if q.Unpriced {
		where = append(where, "unpriced")
	}

	order, cmp, bound := "DESC", "<", "<="
	if q.Oldest {
		order, cmp, bound = "ASC", ">", ">="
	}

	if q.After != nil {
		at, id := arg(q.After.At), arg(q.After.RequestID)
		where = append(where, "occurred_at "+bound+" "+at, "(occurred_at, request_id) "+cmp+" ("+at+", "+id+")")
	}

	return callsSQL + strings.Join(where, " AND ") +
		"\nORDER BY occurred_at " + order + ", request_id " + order + "\nLIMIT " + arg(q.Limit), args, nil
}

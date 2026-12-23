package people

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mahauber/agentgateway-portal/internal/alerts"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/journal"
)

const (
	changeWithin = 30 * time.Second
	callsBatch   = 5000
	daysBatch    = 31
	rowsBatch    = 500

	changeAttempts = 5

	requestTable = "budget_request"
	raiseTable   = "budget_raise"
	auditTable   = "budget_audit"
	actorColumn  = "actor"
	reasonColumn = "reason"

	erasedMessage = "The person who asked was erased, and this message with them."
)

const (
	holdSQL = `SELECT id FROM person_request WHERE id = $1 AND state = 'open' FOR UPDATE`

	countSQL = `
UPDATE person_request SET counts = jsonb_set(counts, ARRAY[$2], to_jsonb(coalesce((counts->>$2)::bigint, 0) + $3::bigint))
WHERE id = $1`

	admitSQL = `SELECT set_config('agentgateway_portal.erasure', $1, true)`
)

func one(context.Context, pgx.Tx) (int64, error) { return 1, nil }

func (e *erasure) change(ctx context.Context, what string, write func(context.Context, pgx.Tx) (int64, error)) (int64, error) {
	for attempt := 1; ; attempt++ {
		n, err := e.changeOnce(ctx, what, write)

		if pg, ok := errors.AsType[*pgconn.PgError](err); !ok || pg.Code != "40P01" || attempt == changeAttempts {
			return n, err
		}
	}
}

func (e *erasure) changeOnce(ctx context.Context, what string, write func(context.Context, pgx.Tx) (int64, error)) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, changeWithin)
	defer cancel()

	var n int64

	err := pgx.BeginFunc(ctx, e.s.pool, func(tx pgx.Tx) error {
		if what == countCalls || what == countDailySums || what == countCallsDeleted {
			if err := journal.LockMaintenance(ctx, tx); err != nil {
				return err
			}
		}

		tag, err := tx.Exec(ctx, holdSQL, e.row)
		if err != nil {
			return err
		}

		if tag.RowsAffected() == 0 {
			return errErasureClosed
		}

		if _, err := tx.Exec(ctx, admitSQL, ErasedPerson); err != nil {
			return err
		}

		if n, err = write(ctx, tx); err != nil || n == 0 {
			return err
		}

		_, err = tx.Exec(ctx, countSQL, e.row, what, n)

		return err
	})
	if err != nil {
		return 0, fmt.Errorf("people: erase %s: %w", what, err)
	}

	return n, nil
}

type batch struct {
	write func(context.Context, pgx.Tx) (int64, error)
	full  func(n int64) bool
}

func (e *erasure) inBatches(ctx context.Context, what, preview string, args []any, b batch) error {
	if e.dry {
		var n int
		if err := e.s.pool.QueryRow(ctx, preview, args...).Scan(&n); err != nil {
			return fmt.Errorf("people: count %s: %w", what, err)
		}

		e.counts.add(what, n)

		return nil
	}

	for {
		n, err := e.change(ctx, what, b.write)
		if err != nil {
			return err
		}

		if !b.full(n) {
			return nil
		}
	}
}

func execute(limit int64, sql string, args ...any) batch {
	return batch{
		write: func(ctx context.Context, tx pgx.Tx) (int64, error) {
			tag, err := tx.Exec(ctx, sql, args...)

			return tag.RowsAffected(), err
		},
		full: func(n int64) bool { return n >= limit },
	}
}

const (
	countCallsSQL = `SELECT count(*) FROM journal_event WHERE caller_kind = 'person' AND caller_id = ANY($1)`

	renameCallsSQL = `
WITH picked AS (
    SELECT occurred_at, request_id FROM journal_event
    WHERE caller_kind = 'person' AND caller_id = ANY($1)
    ORDER BY occurred_at, request_id LIMIT $3 FOR UPDATE
)
UPDATE journal_event e SET caller_id = $2, caller_name = NULL
FROM picked p WHERE e.occurred_at = p.occurred_at AND e.request_id = p.request_id`

	deleteCallsSQL = `
WITH picked AS (
    SELECT occurred_at, request_id FROM journal_event
    WHERE caller_kind = 'person' AND caller_id = $1
    ORDER BY occurred_at, request_id LIMIT $2 FOR UPDATE
)
DELETE FROM journal_event e USING picked p WHERE e.occurred_at = p.occurred_at AND e.request_id = p.request_id`
)

func (e *erasure) calls(ctx context.Context) error {
	ids := e.person().JournalIDs

	return e.inBatches(ctx, countCalls, countCallsSQL, []any{ids}, execute(callsBatch, renameCallsSQL, ids, e.randomID, callsBatch))
}

func (e *erasure) deleteCalls(ctx context.Context) error {
	return e.inBatches(ctx, countCallsDeleted, "", nil, execute(callsBatch, deleteCallsSQL, e.randomID, callsBatch))
}

const (
	countDaysSQL = `SELECT count(*) FROM journal_daily WHERE caller_kind = 'person' AND caller_id = ANY($1)`

	pickDaysSQL = `
SELECT caller_id, day FROM journal_daily WHERE caller_kind = 'person' AND caller_id = ANY($1)
GROUP BY caller_id, day ORDER BY caller_id, day LIMIT $2`

	lockDaysSQL = `
SELECT ctid::text FROM journal_daily
WHERE caller_kind = 'person' AND (caller_id, day) IN (SELECT * FROM unnest($1::text[], $2::date[]))
ORDER BY caller_kind, caller_id, day, cost_center, model, real_model, client, gateway, tags FOR UPDATE`

	moveDaysSQL = `
WITH moved AS (
    DELETE FROM journal_daily WHERE ctid = ANY($1::text[]::tid[]) RETURNING *
), added AS (
    INSERT INTO journal_daily AS d (caller_kind, caller_id, day, cost_center, model, real_model, client, gateway, tags,
        requests, unpriced_requests, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_eur,
        cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur, last_call_at)
    SELECT caller_kind, $2::text, day, cost_center, model, real_model, client, gateway, tags,
        sum(requests), sum(unpriced_requests), sum(input_tokens), sum(output_tokens), sum(cache_read_tokens),
        sum(cache_write_tokens), sum(cost_eur), sum(cost_input_eur), sum(cost_output_eur), sum(cost_cache_read_eur),
        sum(cost_cache_write_eur), max(last_call_at)
    FROM moved
    GROUP BY caller_kind, day, cost_center, model, real_model, client, gateway, tags
    ORDER BY caller_kind, day, cost_center, model, real_model, client, gateway, tags
    ON CONFLICT (caller_kind, caller_id, day, cost_center, model, real_model, client, gateway, tags) DO UPDATE SET
        requests = d.requests + excluded.requests,
        unpriced_requests = d.unpriced_requests + excluded.unpriced_requests,
        input_tokens = d.input_tokens + excluded.input_tokens,
        output_tokens = d.output_tokens + excluded.output_tokens,
        cache_read_tokens = d.cache_read_tokens + excluded.cache_read_tokens,
        cache_write_tokens = d.cache_write_tokens + excluded.cache_write_tokens,
        cost_eur = d.cost_eur + excluded.cost_eur,
        cost_input_eur = d.cost_input_eur + excluded.cost_input_eur,
        cost_output_eur = d.cost_output_eur + excluded.cost_output_eur,
        cost_cache_read_eur = d.cost_cache_read_eur + excluded.cost_cache_read_eur,
        cost_cache_write_eur = d.cost_cache_write_eur + excluded.cost_cache_write_eur,
        last_call_at = greatest(d.last_call_at, excluded.last_call_at)
)
SELECT count(*) FROM moved`

	countMonthsSQL = `
SELECT count(*) FROM journal_monthly m WHERE m.caller_kind = 'person' AND m.caller_id = ANY($1)
    AND NOT EXISTS (SELECT FROM journal_daily d WHERE d.caller_kind = 'person' AND d.caller_id = m.caller_id
        AND d.day >= m.month AND d.day < (m.month + interval '1 month'))`
)

func (e *erasure) dailySums(ctx context.Context) error {
	ids := e.person().JournalIDs

	days := 0
	move := func(ctx context.Context, tx pgx.Tx) (n int64, err error) {
		n, days, err = e.moveDays(ctx, tx)

		return n, err
	}

	if err := e.inBatches(ctx, countDailySums, countDaysSQL, []any{ids}, batch{write: move, full: func(int64) bool { return days == daysBatch }}); err != nil {
		return err
	}

	return e.countLeft(ctx, leftMonthlySums, countMonthsSQL, ids)
}

func (e *erasure) moveDays(ctx context.Context, tx pgx.Tx) (moved int64, picks int, err error) {
	picked, err := collect[struct {
		ID  string
		Day time.Time
	}](ctx, tx, "days", pickDaysSQL, e.person().JournalIDs, daysBatch)
	if err != nil || len(picked) == 0 {
		return 0, 0, err
	}

	ids, days := make([]string, 0, len(picked)), make([]time.Time, 0, len(picked))
	for _, p := range picked {
		ids, days = append(ids, p.ID), append(days, p.Day)
	}

	locked, err := collect[struct{ Row string }](ctx, tx, "daily sums", lockDaysSQL, ids, days)
	if err != nil {
		return 0, 0, err
	}

	rows := make([]string, 0, len(locked))
	for _, l := range locked {
		rows = append(rows, l.Row)
	}

	err = tx.QueryRow(ctx, moveDaysSQL, rows, e.randomID).Scan(&moved)

	return moved, len(picked), err
}

func (e *erasure) countLeft(ctx context.Context, what, sql string, args ...any) error {
	var n int
	if err := e.s.pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
		return fmt.Errorf("people: count %s: %w", what, err)
	}

	e.left.add(what, n)

	return nil
}

const (
	personSessions = `FROM auth_session WHERE (subject, issuer) ` + isPerson

	otherSessionsSQL = `
SELECT count(DISTINCT (subject, issuer)) FROM auth_session
WHERE person_id <> '' AND person_id = ANY($3) AND NOT (subject, issuer) ` + isPerson
)

func (e *erasure) sessions(ctx context.Context) error {
	subjects, issuers := e.person().subjects(), e.person().issuers()

	if err := e.inBatches(ctx, countSessions, `SELECT count(*) `+personSessions, []any{subjects, issuers},
		execute(math.MaxInt64, `DELETE `+personSessions, subjects, issuers)); err != nil {
		return err
	}

	return e.countLeft(ctx, leftSessions, otherSessionsSQL, subjects, issuers, e.person().JournalIDs)
}

type personUpdate struct {
	what   string
	table  string
	set    string
	column string
	where  string
}

func (u personUpdate) from() string {
	return ` WHERE (` + u.column + `_subject, ` + u.column + `_issuer) ` + isPerson + u.where
}

func (u personUpdate) sql() string {
	return `UPDATE ` + u.table + ` SET ` + u.column + ` = $3, ` + u.column + `_subject = $3` + u.set +
		` WHERE id IN (SELECT id FROM ` + u.table + u.from() + ` ORDER BY id LIMIT $4 FOR UPDATE)`
}

var requesters = []personUpdate{
	{what: countBudgetRequests, table: requestTable, column: "requester", set: ", reason = '" + removed + "'"},
	{what: countBudgetActions, table: auditTable, column: actorColumn, set: ", reason = '" + removed + "'", where: " AND kind = 'request'"},
}

func (e *erasure) actors() []personUpdate {
	return []personUpdate{
		{what: countBudgetRequests, table: requestTable, column: "decider"},
		{what: countRaises, table: raiseTable, column: actorColumn},
		{what: countBudgetActions, table: auditTable, column: actorColumn, where: " AND kind <> 'request'"},
		{what: countPersonRequests, table: "person_request", column: actorColumn, where: fmt.Sprintf(" AND id <> %d", e.row)},
	}
}

func (e *erasure) update(ctx context.Context, list []personUpdate) error {
	subjects, issuers := e.person().subjects(), e.person().issuers()

	for _, u := range list {
		if err := e.inBatches(ctx, u.what, `SELECT count(*) FROM `+u.table+u.from(), []any{subjects, issuers},
			execute(rowsBatch, u.sql(), subjects, issuers, ErasedPerson, rowsBatch)); err != nil {
			return err
		}
	}

	return nil
}

func (e *erasure) budgetRequests(ctx context.Context) error { return e.update(ctx, requesters) }

func (e *erasure) ownActions(ctx context.Context) error {
	if e.actions == ReplaceActions {
		return e.update(ctx, e.actors())
	}

	for _, u := range e.actors() {
		if err := e.countLeft(ctx, leftOwnActions, `SELECT count(*) FROM `+u.table+u.from(), e.person().subjects(), e.person().issuers()); err != nil {
			return err
		}
	}

	return nil
}

const alertsOfRequests = `
WHERE rule = $1 AND message <> $2 AND subject IN (
    SELECT id::text FROM budget_request WHERE requester_subject = $3 OR (requester_subject, requester_issuer) IN (
        SELECT * FROM unnest($4::text[], $5::text[])))`

func (e *erasure) alertMessages(ctx context.Context) error {
	args := []any{alerts.RuleBudgetRequest, erasedMessage, ErasedPerson, e.person().subjects(), e.person().issuers()}

	return e.inBatches(ctx, countAlerts, `SELECT count(*) FROM alert `+alertsOfRequests, args,
		execute(math.MaxInt64, `UPDATE alert SET message = $2 `+alertsOfRequests, args...))
}

type valuesRow struct {
	ID         int64
	Gateway    string
	Kind       budgets.TargetKind
	Descriptor []string
	Values     []string
}

func (e *erasure) budgetValues(ctx context.Context) error {
	for _, t := range []struct{ what, table string }{
		{countBudgetRequests, requestTable}, {countRaises, raiseTable}, {countBudgetActions, auditTable},
	} {
		rows, err := e.s.pool.Query(ctx, `SELECT id, gateway, coalesce(target_kind, 'budget'), descriptor, budget_values FROM `+t.table+
			` WHERE budget_values && $1 ORDER BY id`, e.person().JournalIDs)
		if err != nil {
			return fmt.Errorf("people: read values of %s: %w", t.table, err)
		}

		found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[valuesRow])
		if err != nil {
			return fmt.Errorf("people: read values of %s: %w", t.table, err)
		}

		for batch := range slices.Chunk(e.withPerson(found), rowsBatch) {
			if e.dry {
				e.counts.add(t.what, len(batch))

				continue
			}

			if _, err := e.change(ctx, t.what, func(ctx context.Context, tx pgx.Tx) (int64, error) {
				return e.replaceValues(ctx, tx, t.table, batch)
			}); err != nil {
				return err
			}
		}
	}

	return nil
}

func (e *erasure) withPerson(rows []valuesRow) []valuesRow {
	var out []valuesRow

	for _, r := range rows {
		if r.Kind == budgets.TargetKey {
			continue
		}

		named, unknown := false, false

		for i, name := range r.Descriptor[:min(len(r.Descriptor), len(r.Values))] {
			if slices.Contains(e.person().JournalIDs, r.Values[i]) {
				f := e.doc.field(r.Gateway, name)
				named, unknown = named || f == budgets.Caller, unknown || f == ""
			}
		}

		if unknown {
			e.left.add(leftUnknownEntry, 1)
		}

		if named {
			out = append(out, r)
		}
	}

	return out
}

func (e *erasure) replaceValues(ctx context.Context, tx pgx.Tx, table string, rows []valuesRow) (int64, error) {
	var n int64

	for _, r := range rows {
		written, err := e.replaceValue(ctx, tx, table, r, ErasedPerson)
		if pg, ok := errors.AsType[*pgconn.PgError](err); ok && pg.Code == "23505" {
			written, err = e.replaceValue(ctx, tx, table, r, fmt.Sprintf("%s-%d", ErasedPerson, r.ID))
		}

		if err != nil {
			return 0, err
		}

		n += written
	}

	return n, nil
}

func (e *erasure) replaceValue(ctx context.Context, tx pgx.Tx, table string, r valuesRow, id string) (int64, error) {
	next := slices.Clone(r.Values)

	for i, name := range r.Descriptor[:min(len(r.Descriptor), len(r.Values))] {
		if e.doc.field(r.Gateway, name) == budgets.Caller && slices.Contains(e.person().JournalIDs, r.Values[i]) {
			next[i] = id
		}
	}

	var n int64

	err := pgx.BeginFunc(ctx, tx, func(save pgx.Tx) error {
		tag, err := save.Exec(ctx, `UPDATE `+table+` SET budget_values = $3 WHERE id = $1 AND budget_values = $2`, r.ID, r.Values, next)
		n = tag.RowsAffected()

		return err
	})

	return n, err
}

type textRow struct {
	ID    int64
	Texts []string
}

type textColumn struct {
	what, table string
	columns     []string
}

var textColumns = []textColumn{
	{countBudgetRequests, requestTable, []string{reasonColumn, "decision"}},
	{countRaises, raiseTable, []string{reasonColumn}},
	{countBudgetActions, auditTable, []string{reasonColumn}},
	{countAlerts, "alert", []string{"message"}},
	{countPersonRequests, "person_request", []string{reasonColumn}},
}

func (t textColumn) joined() string { return `concat_ws(E'\n', ` + strings.Join(t.columns, ", ") + `)` }

func (t textColumn) holding() string {
	return ` WHERE EXISTS (
    SELECT FROM unnest($1::text[]) AS term WHERE position(lower(term` + unicodeRules + `) IN lower(` + t.joined() + unicodeRules + `)) > 0)`
}

func (e *erasure) texts(ctx context.Context) error {
	terms := e.idsInText()

	for _, email := range e.person().Emails {
		if !containsFold(e.doc.contested, email) {
			terms = append(terms, email)
		}
	}

	for _, t := range textColumns {
		if err := e.tableTexts(ctx, t, terms); err != nil {
			return err
		}
	}

	return nil
}

func (e *erasure) tableTexts(ctx context.Context, t textColumn, terms []string) error {
	what, table, columns := t.what, t.table, t.columns
	array := `ARRAY[` + strings.Join(columns, ", ") + `]`

	rows, err := e.s.pool.Query(ctx, `SELECT id, `+array+` FROM `+table+t.holding()+` ORDER BY id`, terms)
	if err != nil {
		return fmt.Errorf("people: read texts of %s: %w", table, err)
	}

	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[textRow])
	if err != nil {
		return fmt.Errorf("people: read texts of %s: %w", table, err)
	}

	found = slices.DeleteFunc(found, func(r textRow) bool { return slices.Equal(e.eachText(r.Texts), r.Texts) })

	set := make([]string, 0, len(columns))
	for i, c := range columns {
		set = append(set, fmt.Sprintf("%s = ($3::text[])[%d]", c, i+1))
	}

	for batch := range slices.Chunk(found, rowsBatch) {
		if e.dry {
			e.counts.add(what, len(batch))

			continue
		}

		if _, err := e.change(ctx, what, func(ctx context.Context, tx pgx.Tx) (int64, error) {
			var n int64

			for _, r := range batch {
				tag, err := tx.Exec(ctx, `UPDATE `+table+` SET `+strings.Join(set, ", ")+` WHERE id = $1 AND `+array+` = $2`, r.ID, r.Texts, e.eachText(r.Texts))
				if err != nil {
					return 0, err
				}

				n += tag.RowsAffected()
			}

			return n, nil
		}); err != nil {
			return err
		}
	}

	return nil
}

func (e *erasure) eachText(list []string) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = e.text(s)
	}

	return out
}

const (
	personTiers      = `FROM journal_tier WHERE caller_id = ANY($1)`
	personCarryOvers = `budget_carry_over WHERE person = ANY($1)`

	eraseCarryOversSQL = `
UPDATE budget_carry_over
SET person = CASE WHEN state IN ('pending', 'unknown') THEN $2::text || '-' || id ELSE $2::text END
WHERE person = ANY($1)`
)

func (e *erasure) budgetTiers(ctx context.Context) error {
	ids := e.person().JournalIDs

	if err := e.inBatches(ctx, countBudgetTiers, `SELECT count(*) `+personTiers, []any{ids},
		execute(math.MaxInt64, `DELETE `+personTiers, ids)); err != nil {
		return err
	}

	return e.inBatches(ctx, countCarryOvers, `SELECT count(*) FROM `+personCarryOvers, []any{ids},
		execute(math.MaxInt64, eraseCarryOversSQL, ids, ErasedPerson))
}

type step struct {
	name string
	run  func(context.Context) error
}

func (e *erasure) steps(clusters []cluster) []step {
	return []step{
		{"calls", e.calls},
		{"daily sums", e.dailySums},
		{"budget tiers", e.budgetTiers},
		{"sessions", e.sessions},
		{"alerts", e.alertMessages},
		{"budget requests", e.budgetRequests},
		{"own actions", e.ownActions},
		{"budget values", e.budgetValues},
		{"texts", e.texts},
		{"keys", func(ctx context.Context) error { return e.secrets(ctx, clusters) }},
		{"revisions", func(ctx context.Context) error { return e.revisions(ctx, clusters) }},
	}
}

func (e *erasure) run(ctx context.Context, clusters []cluster) error {
	for _, st := range e.steps(clusters) {
		if err := errors.Join(st.run(ctx), e.s.stopAfter(st.name)); err != nil {
			return fmt.Errorf("%s: %w", st.name, err)
		}
	}

	return nil
}

func (s *Service) stopAfter(name string) error {
	if s.stop == nil {
		return nil
	}

	return s.stop(name)
}

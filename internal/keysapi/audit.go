package keysapi

import (
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"math/big"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

var monthPattern = regexp.MustCompile(`^[0-9]{4}-(0[1-9]|1[0-2])$`)

// The kinds of rows of the audit log.
const (
	KindKey       = "key"
	KindAmount    = string(budgets.KindAmount)
	KindRequest   = string(budgets.KindRequest)
	KindDecline   = string(budgets.KindDecline)
	KindRaise     = string(budgets.KindRaise)
	KindCarryOver = string(budgets.KindCarryOver)
)

// The actions of budget rows.
const (
	ActionAmountSet         = "amount_set"
	ActionAmountRemoved     = "amount_removed"
	ActionBudgetRequested   = "budget_requested"
	ActionRequestDeclined   = "request_declined"
	ActionBudgetRaised      = "budget_raised"
	ActionBudgetCarriedOver = "budget_carried_over"
)

var budgetKinds = []string{KindAmount, KindRequest, KindDecline, KindRaise, KindCarryOver}

var budgetActions = map[budgets.Kind]string{
	budgets.KindRequest: ActionBudgetRequested, budgets.KindDecline: ActionRequestDeclined, budgets.KindRaise: ActionBudgetRaised,
	budgets.KindCarryOver: ActionBudgetCarriedOver,
}

// BudgetAudit lists the rows of the budget audit log; *budgets.AuditLog is one.
type BudgetAudit interface {
	List(ctx context.Context, f budgets.AuditFilter) ([]budgets.AuditRow, error)
}

type revisionJSON struct {
	Kind         string         `json:"kind"`
	Name         string         `json:"name"`
	Revision     int            `json:"revision"`
	Time         time.Time      `json:"time"`
	Actor        string         `json:"actor"`
	ActorSubject string         `json:"actor_subject,omitempty"`
	ActorIssuer  string         `json:"actor_issuer,omitempty"`
	ActorRole    keys.ActorRole `json:"actor_role,omitempty"`
	Action       keys.Action    `json:"action"`
	Result       keys.Result    `json:"result"`
	Change       keys.Change    `json:"change"`
	Reason       string         `json:"reason"`
	Message      string         `json:"message,omitempty"`
	Count        int            `json:"count,omitempty"`
	LastTime     time.Time      `json:"last_time,omitzero"`
}

type budgetChangeJSON struct {
	Dimension      string       `json:"dimension"`
	Values         []string     `json:"values"`
	Month          string       `json:"month"`
	Amount         *money.Units `json:"amount"`
	PreviousAmount *money.Units `json:"previous_amount"`
	Target         string       `json:"target,omitempty"`
	Key            string       `json:"key,omitempty"`
	RequestID      *int64       `json:"request_id,omitempty"`
	RaiseID        *int64       `json:"raise_id,omitempty"`
}

type amountJSON struct {
	Kind         string           `json:"kind"`
	Time         time.Time        `json:"time"`
	Actor        string           `json:"actor"`
	ActorSubject string           `json:"actor_subject,omitempty"`
	ActorIssuer  string           `json:"actor_issuer,omitempty"`
	Action       string           `json:"action"`
	Result       keys.Result      `json:"result"`
	Reason       string           `json:"reason"`
	Message      string           `json:"message,omitempty"`
	Budget       budgetChangeJSON `json:"budget"`
}

type auditRow struct {
	time   time.Time
	key    *keys.Revision
	amount *budgets.AuditRow
}

func revisionOf(r keys.Revision) revisionJSON {
	return revisionJSON{
		Kind: KindKey, Name: r.Key, Revision: r.Number, Time: r.Time.UTC(), Actor: r.Actor,
		ActorSubject: r.ActorSubject, ActorIssuer: r.ActorIssuer, ActorRole: r.ActorRole,
		Action: r.Action, Result: r.Result, Change: r.Change, Reason: r.Reason, Message: r.Message,
		Count: r.Count, LastTime: r.LastTime.UTC(),
	}
}

func actionOf(r budgets.AuditRow) string {
	switch {
	case r.Kind != budgets.KindAmount:
		return budgetActions[r.Kind]
	case r.Units == nil:
		return ActionAmountRemoved
	}

	return ActionAmountSet
}

// ResultUnknown is the result of a raise or a carry-over that was sent without an answer.
const ResultUnknown keys.Result = "unknown"

func resultOf(r budgets.AuditRow) keys.Result {
	switch r.Result {
	case budgets.ResultFailed:
		return keys.ResultFailed
	case budgets.ResultPending:
		return keys.ResultPending
	case budgets.ResultUnknown:
		return ResultUnknown
	}

	return keys.ResultDone
}

func (h *handler) amountOf(r budgets.AuditRow) amountJSON {
	out := amountJSON{
		Kind: string(r.Kind), Time: r.At.UTC(), Actor: r.Actor.Name, ActorSubject: r.Actor.Subject, ActorIssuer: r.Actor.Issuer,
		Action: actionOf(r), Result: resultOf(r), Reason: r.Reason, Message: r.Error,
		Budget: budgetChangeJSON{
			Dimension: budgets.DimensionID(r.Descriptor), Values: r.Values, Month: r.Month,
			Amount: h.amount(r.Units), PreviousAmount: h.amount(r.PreviousUnits), Target: string(r.TargetKind),
			RequestID: r.RequestID, RaiseID: r.RaiseID,
		},
	}

	if r.TargetKind == budgets.TargetKey && len(r.Values) == 1 {
		out.Budget.Key = r.Values[0]
	}

	return out
}

func (h *handler) amount(units *int64) *money.Units {
	if units == nil || h.UnitsPerCurrencyUnit <= 0 {
		return nil
	}

	m, err := money.FromRat(big.NewRat(*units, h.UnitsPerCurrencyUnit))
	if err != nil {
		return nil
	}

	return &m
}

func (h *handler) auditRows(w http.ResponseWriter, r *http.Request) ([]auditRow, bool) {
	q := r.URL.Query()
	f := keys.AuditFilter{Month: q.Get("month"), Action: q.Get("action"), Actor: q.Get("actor"), Key: q.Get("key")}
	kind := q.Get("kind")

	switch {
	case f.Month != "" && !monthPattern.MatchString(f.Month):
		h.fail(w, r, &requestError{msg: "month must be YYYY-MM"})

		return nil, false
	case kind != "" && kind != KindKey && !slices.Contains(budgetKinds, kind):
		h.fail(w, r, &requestError{msg: "kind must be key, amount, request, decline, raise or carry_over"})

		return nil, false
	}

	var out []auditRow

	if kind == "" || kind == KindKey {
		revs, err := h.gw.Keys.Audit(r.Context(), f)
		if err != nil {
			h.fail(w, r, err)

			return nil, false
		}

		for i := range revs {
			out = append(out, auditRow{time: revs[i].Time, key: &revs[i]})
		}
	}

	if kind != KindKey {
		amounts, err := h.amountRows(r.Context(), f, budgets.Kind(kind))
		if err != nil {
			h.fail(w, r, err)

			return nil, false
		}

		out = append(out, amounts...)
	}

	slices.SortStableFunc(out, func(a, b auditRow) int { return cmp.Compare(b.time.UnixNano(), a.time.UnixNano()) })

	return out, true
}

func (h *handler) amountRows(ctx context.Context, f keys.AuditFilter, kind budgets.Kind) ([]auditRow, error) {
	if h.BudgetAudit == nil {
		return nil, nil
	}

	rows, err := h.BudgetAudit.List(ctx, budgets.AuditFilter{Gateway: h.gw.Name, Month: f.Month, Actor: f.Actor, Kind: kind})
	if err != nil {
		return nil, err
	}

	var out []auditRow

	for i := range rows {
		row := rows[i]

		switch {
		case f.Key != "" && (row.TargetKind != budgets.TargetKey || len(row.Values) != 1 || !strings.Contains(row.Values[0], f.Key)):
			continue
		case f.Action != "" && f.Action != actionOf(row) && f.Action != string(resultOf(row)):
			continue
		}

		out = append(out, auditRow{time: row.At, amount: &rows[i]})
	}

	return out, nil
}

func (h *handler) audit(w http.ResponseWriter, r *http.Request) {
	rows, ok := h.auditRows(w, r)
	if !ok {
		return
	}

	out := make([]any, 0, len(rows))

	for _, row := range rows {
		if row.key != nil {
			out = append(out, revisionOf(*row.key))
		} else {
			out = append(out, h.amountOf(*row.amount))
		}
	}

	writeJSON(w, http.StatusOK, out)
}

func (h *handler) auditCSV(w http.ResponseWriter, r *http.Request) {
	rows, ok := h.auditRows(w, r)
	if !ok {
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="audit.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	out := csv.NewWriter(w)
	_ = out.Write([]string{
		"time", "key", "revision", "actor", "action", "result", "reason", "change", "actor_subject", "actor_issuer", "count", "last_time",
		"kind", "budget", "values", "month", "amount", "previous_amount", "request_id", "raise_id", "error",
		"actor_role",
	})

	for _, row := range rows {
		if row.key != nil {
			_ = out.Write(keyLine(*row.key))
		} else {
			_ = out.Write(amountLine(h.amountOf(*row.amount)))
		}
	}

	out.Flush()
}

func keyLine(rev keys.Revision) []string {
	change, err := json.Marshal(rev.Change)
	if err != nil {
		change = nil
	}

	return []string{
		rev.Time.UTC().Format(time.RFC3339),
		defuse(rev.Key),
		strconv.Itoa(rev.Number),
		defuse(rev.Actor),
		defuse(string(rev.Action)),
		defuse(string(rev.Result)),
		defuse(rev.Reason),
		defuse(string(change)),
		defuse(rev.ActorSubject),
		defuse(rev.ActorIssuer),
		strconv.Itoa(max(rev.Count, 1)),
		lastTime(rev),
		KindKey, "", "", "", "", "", "", "", "",
		defuse(string(rev.ActorRole)),
	}
}

func amountLine(a amountJSON) []string {
	text := func(u *money.Units) string {
		if u == nil {
			return ""
		}

		return u.String()
	}

	id := func(n *int64) string {
		if n == nil {
			return ""
		}

		return strconv.FormatInt(*n, 10)
	}

	values := make([]string, 0, len(a.Budget.Values))
	for _, v := range a.Budget.Values {
		values = append(values, defuse(v))
	}

	return []string{
		a.Time.Format(time.RFC3339), defuse(a.Budget.Key), "", defuse(a.Actor), a.Action, string(a.Result), defuse(a.Reason), "",
		defuse(a.ActorSubject), defuse(a.ActorIssuer), "1", "",
		a.Kind, defuse(a.Budget.Dimension), strings.Join(values, "/"), a.Budget.Month, text(a.Budget.Amount), text(a.Budget.PreviousAmount),
		id(a.Budget.RequestID), id(a.Budget.RaiseID), defuse(a.Message),
		"",
	}
}

func lastTime(rev keys.Revision) string {
	if rev.LastTime.IsZero() {
		return ""
	}

	return rev.LastTime.UTC().Format(time.RFC3339)
}

func defuse(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}

	return s
}

func revisionsJSON(revs []keys.Revision) []revisionJSON {
	out := make([]revisionJSON, 0, len(revs))
	for _, r := range revs {
		out = append(out, revisionOf(r))
	}

	return out
}

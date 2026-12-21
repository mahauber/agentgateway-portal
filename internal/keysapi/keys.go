package keysapi

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const (
	dateLayout         = "2006-01-02"
	defaultOverlapDays = 7
	maxOverlapDays     = 3650
	maxIntervalDays    = 3650
	day                = 24 * time.Hour
)

type generationJSON struct {
	Generation int       `json:"generation"`
	Expires    time.Time `json:"expires"`
	Secret     string    `json:"secret"`
}

type keyJSON struct {
	Name              string            `json:"name"`
	Status            keys.Status       `json:"status"`
	Managed           bool              `json:"managed"`
	Owner             *identity.Contact `json:"owner"`
	OwnerAmbiguous    bool              `json:"owner_ambiguous"`
	Metadata          map[string]string `json:"metadata"`
	Alerts            *keys.Alerts      `json:"alerts"`
	Purpose           string            `json:"purpose"`
	CostCenter        string            `json:"cost_center"`
	Models            []string          `json:"models"`
	MonthlyBudget     *money.Units      `json:"monthly_budget"`
	BudgetMode        budget.Mode       `json:"budget_mode"`
	ThrottleRPM       *int64            `json:"throttle_requests_per_minute,omitempty"`
	BudgetWarning     *int              `json:"budget_warning"`
	RequestsPerMinute *int64            `json:"requests_per_minute,omitempty"`
	TokensPerMinute   *int64            `json:"tokens_per_minute,omitempty"`
	Issued            time.Time         `json:"issued,omitzero"`
	Expires           *time.Time        `json:"expires"`
	BeyondMaxLifetime bool              `json:"beyond_max_lifetime"`
	RotationInterval  *int              `json:"rotation_interval_days,omitempty"`
	RotationDueAt     *time.Time        `json:"rotation_due_at,omitempty"`
	RotationDue       bool              `json:"rotation_due"`
	CreatedBy         string            `json:"created_by,omitempty"`
	Generations       []generationJSON  `json:"generations"`
	SpendMonth        *money.Units      `json:"spend_month"`
	CreditedMonth     *money.Units      `json:"credited_month,omitempty"`
	UsedPercent       *int              `json:"used_percent"`
	LastCall          *time.Time        `json:"last_call"`
	ResourceVersion   string            `json:"resource_version"`
	RevokedAt         *time.Time        `json:"revoked_at,omitempty"`
}

type keyEnvelope struct {
	Key keyJSON `json:"key"`
}

type issued struct {
	Key    keyJSON `json:"key"`
	Secret string  `json:"secret"`
}

type keyDetail struct {
	Key       keyJSON        `json:"key"`
	Usage     *usageJSON     `json:"usage"`
	Revisions []revisionJSON `json:"revisions"`
}

type limitsJSON struct {
	MaxMonthlyBudget     *money.Units  `json:"max_monthly_budget"`
	DefaultMonthlyBudget money.Units   `json:"default_monthly_budget"`
	MaxLifetimeDays      int           `json:"max_lifetime_days"`
	RemoveAfterDays      int           `json:"remove_after_days"`
	RotationOverlaps     []int         `json:"rotation_overlaps"`
	RotationIntervals    []int         `json:"rotation_intervals"`
	BudgetModes          []budget.Mode `json:"budget_modes"`
	DefaultThrottleRPM   int64         `json:"default_throttle_requests_per_minute"`
	BudgetWarnings       []int         `json:"budget_warnings"`
	MetadataNames        []string      `json:"metadata_names"`
	AlertChannels        []string      `json:"alert_channels"`
	AlertThresholds      []int         `json:"alert_budget_thresholds"`
}

type modelSpendJSON struct {
	Model         string      `json:"model"`
	RealModel     string      `json:"real_model"`
	Calls         int64       `json:"calls"`
	Tokens        int64       `json:"tokens"`
	Cost          money.Units `json:"cost"`
	UnpricedCalls int64       `json:"unpriced_calls"`
}

type priceLossJSON struct {
	Model         string    `json:"model"`
	RealModel     string    `json:"real_model"`
	LastPriced    time.Time `json:"last_priced"`
	FirstUnpriced time.Time `json:"first_unpriced"`
	UnpricedCalls int64     `json:"unpriced_calls"`
}

type usageJSON struct {
	Spend       money.Units      `json:"spend"`
	Calls       int64            `json:"calls"`
	TokensIn    int64            `json:"tokens_in"`
	TokensOut   int64            `json:"tokens_out"`
	CacheRead   int64            `json:"cache_read"`
	CacheWrite  int64            `json:"cache_write"`
	ByModel     []modelSpendJSON `json:"by_model"`
	LastClient  string           `json:"last_client"`
	LastCall    *time.Time       `json:"last_call"`
	PriceLosses []priceLossJSON  `json:"price_losses"`
}

func optional(v int64) *int64 {
	if v == 0 {
		return nil
	}

	return &v
}

func (h *handler) month() time.Time {
	now := h.Now().UTC()

	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func (h *handler) keyJSON(k keys.Key, total usage.Total, known bool) keyJSON {
	now := h.Now()
	credited := h.credits[k.Name]
	spent := budgets.Effective(total.Spend, credited)
	out := keyJSON{
		Name:              k.Name,
		Status:            keys.StatusOf(k, spent, known, now),
		Managed:           k.Managed,
		OwnerAmbiguous:    k.OwnerAmbiguous(),
		Metadata:          map[string]string{},
		Purpose:           k.Purpose,
		CostCenter:        k.CostCenter,
		Models:            append([]string{}, k.Models...),
		BudgetMode:        k.BudgetMode,
		ThrottleRPM:       optional(k.ThrottleRequestsPerMinute),
		RequestsPerMinute: optional(k.RequestsPerMinute),
		TokensPerMinute:   optional(k.TokensPerMinute),
		Issued:            k.Issued.UTC(),
		CreatedBy:         k.CreatedBy,
		Generations:       []generationJSON{},
		ResourceVersion:   k.ResourceVersion,
		BeyondMaxLifetime: h.gw.Keys.BeyondMaxLifetime(k, now),
		RotationDue:       k.RotationDueAt(now),
	}

	if k.RotationInterval > 0 {
		days := int(k.RotationInterval / day)
		out.RotationInterval = &days
	}

	if due := k.RotationDue(); !due.IsZero() {
		due = due.UTC()
		out.RotationDueAt = &due
	}

	if k.MonthlyBudget > 0 {
		budget := k.MonthlyBudget
		out.MonthlyBudget = &budget
	}

	if !k.Owner.IsZero() {
		owner := k.Owner
		out.Owner = &owner
	}

	if !k.Alerts.IsZero() {
		alerts := keys.Alerts{Channel: k.Alerts.Channel, BudgetThresholds: slices.Clone(k.Alerts.BudgetThresholds)}
		out.Alerts = &alerts
	}

	maps.Copy(out.Metadata, k.Metadata)

	if !k.Expires.IsZero() {
		expires := k.Expires.UTC()
		out.Expires = &expires
	}

	for _, g := range k.Generations {
		out.Generations = append(out.Generations, generationJSON{Generation: g.Number, Expires: g.Expires.UTC(), Secret: g.Secret})
	}

	if !k.EndedAt.IsZero() {
		at := k.EndedAt.UTC()
		out.RevokedAt = &at
	}

	if known {
		h.addSpend(&out, k, total, credited)
	}

	return out
}

func (h *handler) addSpend(out *keyJSON, k keys.Key, total usage.Total, credited money.Units) {
	spent := budgets.Effective(total.Spend, credited)
	spend, pct := total.Spend, money.Percent(spent, k.MonthlyBudget)
	out.SpendMonth, out.UsedPercent = &spend, &pct

	if credited > 0 {
		out.CreditedMonth = &credited
	}

	if w := h.BudgetWarnings.Reached(spent, k.MonthlyBudget); w > 0 && k.Ended == "" {
		out.BudgetWarning = &w
	}

	if !total.LastCall.IsZero() {
		last := total.LastCall.UTC()
		out.LastCall = &last
	}
}

func withRevoked(r *http.Request) (bool, error) {
	v := r.URL.Query().Get("revoked")
	if v == "" {
		return false, nil
	}

	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, &requestError{msg: "revoked must be true or false"}
	}

	return b, nil
}

type monthSpend struct {
	total, revoked money.Units
	revokedNames   []string
}

func spendOf(totals map[string]usage.Total, listed map[string]bool) monthSpend {
	var m monthSpend

	for name, t := range totals {
		m.total += t.Spend
		if !listed[name] {
			m.revoked += t.Spend
			m.revokedNames = append(m.revokedNames, name)
		}
	}

	return m
}

func (h *handler) listKeys(w http.ResponseWriter, r *http.Request, _ identity.Actor) {
	revoked, err := withRevoked(r)
	if err != nil {
		h.fail(w, r, err)

		return
	}

	list, err := h.gw.Keys.List(r.Context())
	if err == nil {
		err = h.gw.Keys.WithOwners(r.Context(), list)
	}

	if err != nil {
		h.fail(w, r, err)

		return
	}

	totals, uerr := h.Usage.Totals(r.Context(), h.gw.Name, usage.VirtualKey, h.month())
	if uerr != nil {
		h.usageUnavailable(r.Context(), uerr)

		totals = nil
	}

	h.withCredits(r.Context())

	out := make([]keyJSON, 0, len(list))
	listed := make(map[string]bool, len(list))

	for _, k := range list {
		t, ok := totals[k.Name]
		out = append(out, h.keyJSON(k, t, uerr == nil && (ok || k.Managed)))
		listed[k.Name] = true
	}

	spend := spendOf(totals, listed)

	if revoked {
		ended, err := h.gw.Keys.Ended(r.Context(), spend.revokedNames, h.month())
		if err != nil {
			h.fail(w, r, err)

			return
		}

		for _, k := range ended {
			out = append(out, h.keyJSON(k, totals[k.Name], uerr == nil))
		}

		slices.SortStableFunc(out, func(a, b keyJSON) int { return strings.Compare(a.Name, b.Name) })
	}

	body := map[string]any{"gateway": h.gw.Name, "namespace": h.gw.Keys.Bounds().Namespace, "limits": h.limits(), "keys": out, "spend_month": nil, "revoked_spend_month": nil}
	if uerr == nil {
		body["spend_month"], body["revoked_spend_month"] = spend.total, spend.revoked
	}

	writeJSON(w, http.StatusOK, body)
}

func (h *handler) limits() limitsJSON {
	b := h.gw.Keys.Bounds()
	limits := limitsJSON{
		DefaultMonthlyBudget: h.DefaultMonthlyBudget,
		MaxLifetimeDays:      int(b.MaxLifetime / day),
		RemoveAfterDays:      int(b.RemoveAfter / day),
		RotationOverlaps:     []int{},
		RotationIntervals:    []int{},
		BudgetModes:          b.BudgetModes,
		DefaultThrottleRPM:   h.DefaultThrottleRequestsPerMinute,
		BudgetWarnings:       append([]int{}, h.BudgetWarnings...),
		MetadataNames:        append([]string{}, b.MetadataNames...),
		AlertChannels:        append([]string{}, b.AlertChannels...),
		AlertThresholds:      append([]int{}, h.AlertBudgetThresholds...),
	}

	if b.MaxMonthlyBudget > 0 {
		limits.MaxMonthlyBudget = &b.MaxMonthlyBudget
	}

	for _, o := range b.RotationOverlaps {
		limits.RotationOverlaps = append(limits.RotationOverlaps, int(o/day))
	}

	for _, i := range b.RotationIntervals {
		limits.RotationIntervals = append(limits.RotationIntervals, int(i/day))
	}

	return limits
}

func (h *handler) usageUnavailable(ctx context.Context, err error) {
	h.Log.WarnContext(ctx, "usage unavailable", "error", err)
}

func (h *handler) getKey(w http.ResponseWriter, r *http.Request, _ identity.Actor) {
	revoked, err := withRevoked(r)
	if err != nil {
		h.fail(w, r, err)

		return
	}

	name := r.PathValue("name")

	k, revs, err := h.gw.Keys.Get(r.Context(), name)
	ended := revoked && errors.Is(err, keys.ErrNotFound) && keys.ValidName(name)

	if err != nil && !ended {
		h.fail(w, r, err)

		return
	}

	var use *usageJSON

	d, err := h.Usage.Detail(r.Context(), h.gw.Name, usage.VirtualKey, name, h.month())
	if err != nil {
		h.usageUnavailable(r.Context(), err)
	} else if losses, lerr := h.Usage.PriceLosses(r.Context(), h.Now().Add(-usage.PriceLossWindow), h.gw.Name, usage.VirtualKey, name); lerr != nil {
		h.usageUnavailable(r.Context(), lerr)
	} else {
		use = detailJSON(d, losses)
	}

	if ended {
		var gerr error

		k, revs, gerr = h.gw.Keys.GetEnded(r.Context(), name, err == nil && d.Calls > 0)
		if gerr != nil {
			h.fail(w, r, gerr)

			return
		}
	}

	if k.Managed && !ended {
		w.Header().Set("ETag", `"`+k.ResourceVersion+`"`)
	}

	h.withCredits(r.Context())

	writeJSON(w, http.StatusOK, keyDetail{Key: h.keyJSON(k, d.Total, err == nil), Usage: use, Revisions: revisionsJSON(revs)})
}

func detailJSON(d usage.Detail, losses []usage.PriceLoss) *usageJSON {
	out := &usageJSON{
		Spend:       d.Spend,
		Calls:       d.Calls,
		TokensIn:    d.Tokens.Input,
		TokensOut:   d.Tokens.Output,
		CacheRead:   d.Tokens.CacheRead,
		CacheWrite:  d.Tokens.CacheWrite,
		ByModel:     []modelSpendJSON{},
		LastClient:  d.Client,
		PriceLosses: []priceLossJSON{},
	}

	if !d.LastCall.IsZero() {
		last := d.LastCall.UTC()
		out.LastCall = &last
	}

	for _, m := range d.ByModel {
		out.ByModel = append(out.ByModel, modelSpendJSON{
			Model: m.Model, RealModel: m.RealModel, Calls: m.Calls, Tokens: m.Tokens, Cost: m.Spend, UnpricedCalls: m.Unpriced,
		})
	}

	for _, l := range losses {
		out.PriceLosses = append(out.PriceLosses, priceLossJSON{
			Model: l.Model, RealModel: l.RealModel, LastPriced: l.LastPriced, FirstUnpriced: l.FirstUnpriced, UnpricedCalls: l.Unpriced,
		})
	}

	return out
}

type createRequest struct {
	Owner             *identity.Contact `json:"owner"`
	Metadata          map[string]string `json:"metadata"`
	Alerts            *keys.Alerts      `json:"alerts"`
	Name              string            `json:"name"`
	Purpose           string            `json:"purpose"`
	CostCenter        string            `json:"cost_center"`
	Models            []string          `json:"models"`
	MonthlyBudget     string            `json:"monthly_budget"`
	Expires           string            `json:"expires"`
	RequestsPerMinute *int64            `json:"requests_per_minute"`
	TokensPerMinute   *int64            `json:"tokens_per_minute"`
	BudgetMode        string            `json:"budget_mode"`
	ThrottleRPM       *int64            `json:"throttle_requests_per_minute"`
	RotationInterval  *int              `json:"rotation_interval_days"`
}

func parseInterval(days *int) (time.Duration, error) {
	if days == nil {
		return 0, nil
	}

	if *days < 0 || *days > maxIntervalDays {
		return 0, &requestError{msg: "rotation_interval_days must be one of the offered intervals, or 0 for none"}
	}

	return time.Duration(*days) * day, nil
}

func parseBudget(s string) (money.Units, error) {
	m, err := money.Parse(s)
	if err != nil {
		return 0, &requestError{msg: "monthly_budget must be a decimal amount such as 500 or 12.50, with at most five decimals"}
	}

	return m, nil
}

func parseDate(s string) (time.Time, error) {
	t, err := time.ParseInLocation(dateLayout, s, time.UTC)
	if err != nil {
		return time.Time{}, &requestError{msg: "expires must be a date YYYY-MM-DD"}
	}

	return t, nil
}

func (h *handler) createKey(w http.ResponseWriter, r *http.Request, a identity.Actor) {
	var req createRequest
	if err := decode(r, &req); err != nil {
		h.fail(w, r, err)

		return
	}

	monthly, err := parseBudget(req.MonthlyBudget)
	if err != nil {
		h.fail(w, r, err)

		return
	}

	expires, err := parseDate(req.Expires)
	if err != nil {
		h.fail(w, r, err)

		return
	}

	interval, err := parseInterval(req.RotationInterval)
	if err != nil {
		h.fail(w, r, err)

		return
	}

	var owner identity.Contact
	if req.Owner != nil {
		owner = *req.Owner
		if owner.IsZero() {
			h.fail(w, r, &requestError{msg: "owner must name someone; leave it out to make the creator the owner"})

			return
		}
	}

	k, value, err := h.gw.Keys.Create(r.Context(), a, keys.CreateInput{
		Name:                      req.Name,
		Owner:                     owner,
		Metadata:                  req.Metadata,
		Purpose:                   req.Purpose,
		CostCenter:                req.CostCenter,
		Models:                    req.Models,
		MonthlyBudget:             monthly,
		Expires:                   expires,
		RequestsPerMinute:         deref(req.RequestsPerMinute),
		TokensPerMinute:           deref(req.TokensPerMinute),
		BudgetMode:                budget.Mode(req.BudgetMode),
		ThrottleRequestsPerMinute: deref(req.ThrottleRPM),
		RotationInterval:          interval,
		Alerts:                    deref(req.Alerts),
	})
	if err != nil {
		h.fail(w, r, err)

		return
	}

	writeJSON(w, http.StatusCreated, issued{Key: h.keyJSON(k, usage.Total{}, true), Secret: value.Reveal()})
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}

	return *p
}

type limitsRequest struct {
	RequestsPerMinute *int64 `json:"requests_per_minute"`
	TokensPerMinute   *int64 `json:"tokens_per_minute"`
}

type editRequest struct {
	Owner         *identity.Contact `json:"owner"`
	Metadata      map[string]string `json:"metadata"`
	Alerts        *keys.Alerts      `json:"alerts"`
	Purpose       *string           `json:"purpose"`
	CostCenter    *string           `json:"cost_center"`
	Models        []string          `json:"models"`
	MonthlyBudget *string           `json:"monthly_budget"`
	Expires       *string           `json:"expires"`
	Limits        *limitsRequest    `json:"limits"`
	BudgetMode    *string           `json:"budget_mode"`
	ThrottleRPM   *int64            `json:"throttle_requests_per_minute"`
	Interval      *int              `json:"rotation_interval_days"`
	Reason        string            `json:"reason"`
}

func (req editRequest) input() (keys.EditInput, error) {
	in := keys.EditInput{
		Owner: req.Owner, Metadata: req.Metadata, Alerts: req.Alerts,
		Purpose: req.Purpose, CostCenter: req.CostCenter, Models: req.Models, ThrottleRequestsPerMinute: req.ThrottleRPM, Reason: req.Reason,
	}

	if req.BudgetMode != nil {
		m := budget.Mode(*req.BudgetMode)
		in.BudgetMode = &m
	}

	if req.MonthlyBudget != nil {
		b, err := parseBudget(*req.MonthlyBudget)
		if err != nil {
			return keys.EditInput{}, err
		}

		in.MonthlyBudget = &b
	}

	if req.Expires != nil {
		t, err := parseDate(*req.Expires)
		if err != nil {
			return keys.EditInput{}, err
		}

		in.Expires = &t
	}

	if req.Interval != nil {
		d, err := parseInterval(req.Interval)
		if err != nil {
			return keys.EditInput{}, err
		}

		in.RotationInterval = &d
	}

	if req.Limits != nil {
		in.Limits = &keys.Limits{RequestsPerMinute: deref(req.Limits.RequestsPerMinute), TokensPerMinute: deref(req.Limits.TokensPerMinute)}
	}

	return in, nil
}

func ifMatch(r *http.Request) string {
	v := strings.TrimSpace(r.Header.Get("If-Match"))
	v = strings.TrimPrefix(v, "W/")

	return strings.Trim(v, `"`)
}

func (h *handler) editKey(w http.ResponseWriter, r *http.Request, a identity.Actor) {
	var req editRequest
	if err := decode(r, &req); err != nil {
		h.fail(w, r, err)

		return
	}

	in, err := req.input()
	if err != nil {
		h.fail(w, r, err)

		return
	}

	k, err := h.gw.Keys.Edit(r.Context(), a, r.PathValue("name"), ifMatch(r), in)
	if err != nil {
		h.fail(w, r, err)

		return
	}

	w.Header().Set("ETag", `"`+k.ResourceVersion+`"`)
	h.writeKey(w, r, k)
}

func (h *handler) writeKey(w http.ResponseWriter, r *http.Request, k keys.Key) {
	t, err := h.Usage.Totals(r.Context(), h.gw.Name, usage.VirtualKey, h.month())
	if err != nil {
		h.usageUnavailable(r.Context(), err)
	}

	h.withCredits(r.Context())
	writeJSON(w, http.StatusOK, keyEnvelope{Key: h.keyJSON(k, t[k.Name], err == nil)})
}

type rotateRequest struct {
	OverlapDays *int   `json:"overlap_days"`
	Reason      string `json:"reason"`
}

func (h *handler) rotateKey(w http.ResponseWriter, r *http.Request, a identity.Actor) {
	var req rotateRequest
	if err := decode(r, &req); err != nil {
		h.fail(w, r, err)

		return
	}

	overlap := time.Duration(defaultOverlapDays) * day
	if req.OverlapDays != nil {
		overlap = -1
		if d := *req.OverlapDays; d >= 0 && d <= maxOverlapDays {
			overlap = time.Duration(d) * day
		}
	}

	k, value, err := h.gw.Keys.Rotate(r.Context(), a, r.PathValue("name"), keys.RotateInput{Overlap: overlap, Reason: req.Reason})
	if err != nil {
		h.fail(w, r, err)

		return
	}

	writeJSON(w, http.StatusOK, issued{Key: h.keyJSON(k, usage.Total{}, false), Secret: value.Reveal()})
}

type revokeRequest struct {
	Reason      string `json:"reason"`
	ConfirmName string `json:"confirm_name"`
}

func (h *handler) revokeKey(w http.ResponseWriter, r *http.Request, a identity.Actor) {
	var req revokeRequest
	if err := decode(r, &req); err != nil {
		h.fail(w, r, err)

		return
	}

	name := r.PathValue("name")
	if err := h.gw.Keys.Revoke(r.Context(), a, name, keys.RevokeInput{Reason: req.Reason, ConfirmName: req.ConfirmName}); err != nil {
		h.fail(w, r, err)

		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"name": name, "revoked": true})
}

type reasonRequest struct {
	Reason string `json:"reason"`
}

func (h *handler) withReason(w http.ResponseWriter, r *http.Request, act func(reason string) (keys.Key, error)) {
	var req reasonRequest
	if err := decode(r, &req); err != nil {
		h.fail(w, r, err)

		return
	}

	k, err := act(req.Reason)
	if err != nil {
		h.fail(w, r, err)

		return
	}

	w.Header().Set("ETag", `"`+k.ResourceVersion+`"`)
	h.writeKey(w, r, k)
}

func (h *handler) revokePrevious(w http.ResponseWriter, r *http.Request, a identity.Actor) {
	h.withReason(w, r, func(reason string) (keys.Key, error) {
		return h.gw.Keys.RevokePrevious(r.Context(), a, r.PathValue("name"), ifMatch(r), keys.RevokePreviousInput{Reason: reason})
	})
}

func (h *handler) unbindOwner(w http.ResponseWriter, r *http.Request, a identity.Actor) {
	h.withReason(w, r, func(reason string) (keys.Key, error) {
		return h.gw.Keys.UnbindOwner(r.Context(), a, r.PathValue("name"), ifMatch(r), keys.UnbindInput{Reason: reason})
	})
}

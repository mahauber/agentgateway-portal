package keysapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const (
	dateLayout         = "2006-01-02"
	defaultOverlapDays = 7
	maxOverlapDays     = 3650
	day                = 24 * time.Hour
)

type generationJSON struct {
	Generation int       `json:"generation"`
	Expires    time.Time `json:"expires"`
	Secret     string    `json:"secret"`
}

type keyJSON struct {
	Name              string           `json:"name"`
	Status            keys.Status      `json:"status"`
	Managed           bool             `json:"managed"`
	Purpose           string           `json:"purpose"`
	CostCenter        string           `json:"cost_center"`
	Models            []string         `json:"models"`
	MonthlyBudget     *money.Units     `json:"monthly_budget"`
	RequestsPerMinute *int64           `json:"requests_per_minute,omitempty"`
	TokensPerMinute   *int64           `json:"tokens_per_minute,omitempty"`
	Issued            time.Time        `json:"issued,omitzero"`
	Expires           *time.Time       `json:"expires"`
	CreatedBy         string           `json:"created_by,omitempty"`
	Generations       []generationJSON `json:"generations"`
	SpendMonth        *money.Units     `json:"spend_month"`
	UsedPercent       *int             `json:"used_percent"`
	LastCall          *time.Time       `json:"last_call"`
	ResourceVersion   string           `json:"resource_version"`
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
	MaxMonthlyBudget     *money.Units `json:"max_monthly_budget"`
	DefaultMonthlyBudget money.Units  `json:"default_monthly_budget"`
	MaxLifetimeDays      int          `json:"max_lifetime_days"`
	RemoveAfterDays      int          `json:"remove_after_days"`
	RotationOverlaps     []int        `json:"rotation_overlaps"`
}

type modelSpendJSON struct {
	Model         string      `json:"model"`
	RealModel     string      `json:"real_model"`
	Calls         int64       `json:"calls"`
	Tokens        int64       `json:"tokens"`
	Cost          money.Units `json:"cost"`
	UnpricedCalls int64       `json:"unpriced_calls"`
}

type usageJSON struct {
	Spend      money.Units      `json:"spend"`
	Calls      int64            `json:"calls"`
	TokensIn   int64            `json:"tokens_in"`
	TokensOut  int64            `json:"tokens_out"`
	CacheRead  int64            `json:"cache_read"`
	CacheWrite int64            `json:"cache_write"`
	ByModel    []modelSpendJSON `json:"by_model"`
	LastClient string           `json:"last_client"`
	LastCall   *time.Time       `json:"last_call"`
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
	out := keyJSON{
		Name:              k.Name,
		Status:            keys.StatusOf(k, total.Spend, known, h.Now()),
		Managed:           k.Managed,
		Purpose:           k.Purpose,
		CostCenter:        k.CostCenter,
		Models:            append([]string{}, k.Models...),
		RequestsPerMinute: optional(k.RequestsPerMinute),
		TokensPerMinute:   optional(k.TokensPerMinute),
		Issued:            k.Issued.UTC(),
		CreatedBy:         k.CreatedBy,
		Generations:       []generationJSON{},
		ResourceVersion:   k.ResourceVersion,
	}

	if k.MonthlyBudget > 0 {
		budget := k.MonthlyBudget
		out.MonthlyBudget = &budget
	}

	if !k.Expires.IsZero() {
		expires := k.Expires.UTC()
		out.Expires = &expires
	}

	for _, g := range k.Generations {
		out.Generations = append(out.Generations, generationJSON{Generation: g.Number, Expires: g.Expires.UTC(), Secret: g.Secret})
	}

	if known {
		spend, pct := total.Spend, money.Percent(total.Spend, k.MonthlyBudget)
		out.SpendMonth, out.UsedPercent = &spend, &pct

		if !total.LastCall.IsZero() {
			last := total.LastCall.UTC()
			out.LastCall = &last
		}
	}

	return out
}

func (h *handler) listKeys(w http.ResponseWriter, r *http.Request, _ identity.Actor) {
	list, err := h.Keys.List(r.Context())
	if err != nil {
		h.fail(w, r, err)

		return
	}

	totals, err := h.Usage.Totals(r.Context(), usage.VirtualKey, h.month())
	if err != nil {
		h.usageUnavailable(r.Context(), err)
	}

	out := make([]keyJSON, 0, len(list))

	for _, k := range list {
		t, ok := totals[k.Name]
		out = append(out, h.keyJSON(k, t, err == nil && (ok || k.Managed)))
	}

	b := h.Keys.Bounds()
	limits := limitsJSON{
		DefaultMonthlyBudget: h.DefaultMonthlyBudget,
		MaxLifetimeDays:      int(b.MaxLifetime / day),
		RemoveAfterDays:      int(b.RemoveAfter / day),
		RotationOverlaps:     []int{},
	}

	if b.MaxMonthlyBudget > 0 {
		limits.MaxMonthlyBudget = &b.MaxMonthlyBudget
	}

	for _, o := range b.RotationOverlaps {
		limits.RotationOverlaps = append(limits.RotationOverlaps, int(o/day))
	}

	writeJSON(w, http.StatusOK, map[string]any{"namespace": b.Namespace, "limits": limits, "keys": out})
}

func (h *handler) usageUnavailable(ctx context.Context, err error) {
	h.Log.WarnContext(ctx, "usage unavailable", "error", err)
}

func (h *handler) getKey(w http.ResponseWriter, r *http.Request, _ identity.Actor) {
	k, revs, err := h.Keys.Get(r.Context(), r.PathValue("name"))
	if err != nil {
		h.fail(w, r, err)

		return
	}

	var use *usageJSON

	d, err := h.Usage.Detail(r.Context(), usage.VirtualKey, k.Name, h.month())
	if err != nil {
		h.usageUnavailable(r.Context(), err)
	} else {
		use = detailJSON(d)
	}

	if k.Managed {
		w.Header().Set("ETag", `"`+k.ResourceVersion+`"`)
	}

	writeJSON(w, http.StatusOK, keyDetail{Key: h.keyJSON(k, d.Total, err == nil), Usage: use, Revisions: revisionsJSON(revs)})
}

func detailJSON(d usage.Detail) *usageJSON {
	out := &usageJSON{
		Spend:      d.Spend,
		Calls:      d.Calls,
		TokensIn:   d.Tokens.Input,
		TokensOut:  d.Tokens.Output,
		CacheRead:  d.Tokens.CacheRead,
		CacheWrite: d.Tokens.CacheWrite,
		ByModel:    []modelSpendJSON{},
		LastClient: d.Client,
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

	return out
}

type createRequest struct {
	Name              string   `json:"name"`
	Purpose           string   `json:"purpose"`
	CostCenter        string   `json:"cost_center"`
	Models            []string `json:"models"`
	MonthlyBudget     string   `json:"monthly_budget"`
	Expires           string   `json:"expires"`
	RequestsPerMinute *int64   `json:"requests_per_minute"`
	TokensPerMinute   *int64   `json:"tokens_per_minute"`
}

func parseBudget(s string) (money.Units, error) {
	m, err := money.Parse(s)
	if err != nil {
		return 0, &requestError{msg: "monthly_budget must be a decimal string in euro with at most five decimals"}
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

	budget, err := parseBudget(req.MonthlyBudget)
	if err != nil {
		h.fail(w, r, err)

		return
	}

	expires, err := parseDate(req.Expires)
	if err != nil {
		h.fail(w, r, err)

		return
	}

	k, value, err := h.Keys.Create(r.Context(), a, keys.CreateInput{
		Name:              req.Name,
		Purpose:           req.Purpose,
		CostCenter:        req.CostCenter,
		Models:            req.Models,
		MonthlyBudget:     budget,
		Expires:           expires,
		RequestsPerMinute: deref(req.RequestsPerMinute),
		TokensPerMinute:   deref(req.TokensPerMinute),
	})
	if err != nil {
		h.fail(w, r, err)

		return
	}

	writeJSON(w, http.StatusCreated, issued{Key: h.keyJSON(k, usage.Total{}, true), Secret: value.Reveal()})
}

func deref(p *int64) int64 {
	if p == nil {
		return 0
	}

	return *p
}

type limitsRequest struct {
	RequestsPerMinute *int64 `json:"requests_per_minute"`
	TokensPerMinute   *int64 `json:"tokens_per_minute"`
}

type editRequest struct {
	Purpose       *string        `json:"purpose"`
	CostCenter    *string        `json:"cost_center"`
	Models        []string       `json:"models"`
	MonthlyBudget *string        `json:"monthly_budget"`
	Expires       *string        `json:"expires"`
	Limits        *limitsRequest `json:"limits"`
	Reason        string         `json:"reason"`
}

func (req editRequest) input() (keys.EditInput, error) {
	in := keys.EditInput{Purpose: req.Purpose, CostCenter: req.CostCenter, Models: req.Models, Reason: req.Reason}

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

	k, err := h.Keys.Edit(r.Context(), a, r.PathValue("name"), ifMatch(r), in)
	if err != nil {
		h.fail(w, r, err)

		return
	}

	w.Header().Set("ETag", `"`+k.ResourceVersion+`"`)
	h.writeKey(w, r, k)
}

func (h *handler) writeKey(w http.ResponseWriter, r *http.Request, k keys.Key) {
	t, err := h.Usage.Totals(r.Context(), usage.VirtualKey, h.month())
	if err != nil {
		h.usageUnavailable(r.Context(), err)
	}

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

	k, value, err := h.Keys.Rotate(r.Context(), a, r.PathValue("name"), keys.RotateInput{Overlap: overlap, Reason: req.Reason})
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
	if err := h.Keys.Revoke(r.Context(), a, name, keys.RevokeInput{Reason: req.Reason, ConfirmName: req.ConfirmName}); err != nil {
		h.fail(w, r, err)

		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"name": name, "revoked": true})
}

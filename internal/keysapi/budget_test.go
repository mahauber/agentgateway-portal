package keysapi

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

type budgetKey struct {
	Name          string `json:"name"`
	Status        string `json:"status"`
	BudgetMode    string `json:"budget_mode"`
	ThrottleRPM   *int   `json:"throttle_requests_per_minute"`
	BudgetWarning *int   `json:"budget_warning"`
}

func TestBudgetModesAndWarnings(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	s.create(t, "team-a")
	s.create(t, "team-b")

	w := s.admin(t, http.MethodPost, "/api/v1/keys", strings.Replace(fmt.Sprintf(createBody, "team-s"), "}", `,"budget_mode":"soft"}`, 1), nil)
	expect(t, "create soft", w.Code, http.StatusCreated)

	w = s.admin(t, http.MethodPost, "/api/v1/keys",
		strings.Replace(fmt.Sprintf(createBody, "team-t"), "}", `,"budget_mode":"throttle","throttle_requests_per_minute":2}`, 1), nil)
	expect(t, "create throttle, not offered", []any{w.Code, strings.Contains(w.Body.String(), "not offered")}, []any{http.StatusBadRequest, true})

	s.usage.totals["team-a"] = usage.Total{Spend: 12 * money.PerEuro}
	s.usage.totals["team-b"] = usage.Total{Spend: 3 * money.PerEuro}
	s.usage.totals["team-s"] = usage.Total{Spend: 20 * money.PerEuro}

	type list struct {
		Limits struct {
			BudgetModes        []string `json:"budget_modes"`
			DefaultThrottleRPM int      `json:"default_throttle_requests_per_minute"`
			BudgetWarnings     []int    `json:"budget_warnings"`
		} `json:"limits"`
		Keys []budgetKey `json:"keys"`
	}

	l := decodeBody[list](t, s.admin(t, http.MethodGet, "/api/v1/keys", "", nil))
	expect(t, "limits", []any{l.Limits.BudgetModes, l.Limits.DefaultThrottleRPM, l.Limits.BudgetWarnings}, []any{[]string{"hard", "soft"}, 2, []int{80, 100}})

	got := map[string]string{}

	for _, k := range l.Keys {
		warning := "none"
		if k.BudgetWarning != nil {
			warning = strconv.Itoa(*k.BudgetWarning)
		}

		got[k.Name] = fmt.Sprintf("%s %s %s %v", k.Status, k.BudgetMode, warning, k.ThrottleRPM == nil)
	}

	expect(t, "keys", got, map[string]string{
		"team-a": "active hard 80 true",
		"team-b": "active hard none true",
		"team-s": "over_budget soft 100 true",
	})

	created := decodeBody[keyResponse](t, s.admin(t, http.MethodGet, "/api/v1/keys/team-a", "", nil))
	etag := map[string]string{"If-Match": `"` + created.Key.ResourceVersion + `"`}

	w = s.admin(t, http.MethodPatch, "/api/v1/keys/team-a", `{"budget_mode":"throttle","throttle_requests_per_minute":2,"reason":"r"}`, etag)
	expect(t, "edit to throttle, not offered", w.Code, http.StatusBadRequest)

	w = s.admin(t, http.MethodPatch, "/api/v1/keys/team-a", `{"budget_mode":"soft","reason":"keep it running"}`, etag)

	k := decodeBody[struct {
		Key budgetKey `json:"key"`
	}](t, w)
	expect(t, "edit to soft", []any{w.Code, k.Key.BudgetMode, *k.Key.BudgetWarning}, []any{http.StatusOK, "soft", 80})

	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(NewWarningCollector(s.deps))
	expect(t, "gauge", gauge(t, reg), map[string]float64{
		"default hard 100": 0, "default hard 80": 0, "default soft 100": 1, "default soft 80": 2,
		"default throttle 100": 0, "default throttle 80": 0,
		"staging hard 100": 0, "staging hard 80": 0, "staging soft 100": 0, "staging soft 80": 0,
		"staging throttle 100": 0, "staging throttle 80": 0,
	})

	s.usage.mu.Lock()
	s.usage.err = errors.New("journal down")
	s.usage.mu.Unlock()

	expect(t, "gauge without the journal", len(gauge(t, reg)), 0)
}

func gauge(t *testing.T, reg *prometheus.Registry) map[string]float64 {
	t.Helper()

	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}

	out := map[string]float64{}

	for _, f := range families {
		for _, m := range f.GetMetric() {
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}

			out[labels["gateway"]+" "+labels["budget_mode"]+" "+labels["threshold"]] = m.GetGauge().GetValue()
		}
	}

	return out
}

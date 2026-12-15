package keysapi

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
)

type rotationKey struct {
	Name              string  `json:"name"`
	Status            string  `json:"status"`
	ResourceVersion   string  `json:"resource_version"`
	BeyondMaxLifetime bool    `json:"beyond_max_lifetime"`
	RotationInterval  *int    `json:"rotation_interval_days"`
	RotationDueAt     *string `json:"rotation_due_at"`
	RotationDue       bool    `json:"rotation_due"`
}

func (k rotationKey) String() string {
	interval, due := "none", "none"
	if k.RotationInterval != nil {
		interval = strconv.Itoa(*k.RotationInterval)
	}

	if k.RotationDueAt != nil {
		due = *k.RotationDueAt
	}

	return fmt.Sprintf("%s interval=%s due_at=%s due=%v beyond=%v", k.Status, interval, due, k.RotationDue, k.BeyondMaxLifetime)
}

func withInterval(name string, days int) string {
	return strings.Replace(fmt.Sprintf(createBody, name), "}", fmt.Sprintf(`,"rotation_interval_days":%d}`, days), 1)
}

func TestKeys_rotationAndLifetime(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	day := 24 * time.Hour

	w := s.admin(t, http.MethodPost, "/api/v1/keys", withInterval("team-a", 90), nil)
	created := decodeBody[struct {
		Key rotationKey `json:"key"`
	}](t, w)
	expect(t, "created", []any{w.Code, created.Key}, []any{http.StatusCreated, "active interval=90 due_at=2027-03-11T10:00:00Z due=false beyond=false"})

	for _, days := range []int{60, -1, 3651} {
		w := s.admin(t, http.MethodPost, "/api/v1/keys", withInterval(fmt.Sprintf("odd-%d", days+10), days), nil)
		expect(t, fmt.Sprintf("create with %d days", days), []any{w.Code, strings.Contains(w.Body.String(), "rotation_interval_days")}, []any{http.StatusBadRequest, true})
	}

	etag := map[string]string{"If-Match": `"` + created.Key.ResourceVersion + `"`}
	w = s.admin(t, http.MethodPatch, "/api/v1/keys/team-a", `{"rotation_interval_days":30,"reason":"stricter"}`, etag)
	edited := decodeBody[struct {
		Key rotationKey `json:"key"`
	}](t, w)
	expect(t, "edited", []any{w.Code, edited.Key}, []any{http.StatusOK, "active interval=30 due_at=2027-01-10T10:00:00Z due=false beyond=false"})

	etag = map[string]string{"If-Match": `"` + edited.Key.ResourceVersion + `"`}
	w = s.admin(t, http.MethodPatch, "/api/v1/keys/team-a", `{"rotation_interval_days":0,"reason":"manual"}`, etag)
	expect(t, "interval ended", decodeBody[struct {
		Key rotationKey `json:"key"`
	}](t, w).Key, "active interval=none due_at=none due=false beyond=false")

	past := func() time.Time { return testNow.Add(-100 * day) }

	old, err := keys.New(s.c, s.c, keys.Options{Namespace: s.ns, MaxLifetime: 1000 * day, Now: past})
	if err != nil {
		t.Fatal(err)
	}

	in := keys.CreateInput{
		Name: "team-old", Purpose: "old", CostCenter: "CC-1", Models: []string{"low"}, MonthlyBudget: 100_000,
		Expires: testNow.AddDate(2, 0, 0), RotationInterval: 90 * day,
	}

	if _, _, err := old.Create(t.Context(), identity.Actor{Name: "admin1"}, in); err != nil {
		t.Fatal(err)
	}

	foreign := &corev1.Secret{
		Name: "hand-made", Namespace: s.ns, Labels: map[string]string{keys.DefaultSelectorKey: keys.DefaultSelectorValue},
		Data: map[string][]byte{"x": []byte(`{"key":"vk-raw","metadata":{"name":"legacy","models":["low"],"expires":"2029-01-01T00:00:00Z"}}`)},
	}
	if err := s.c.Create(t.Context(), foreign); err != nil {
		t.Fatal(err)
	}

	type list struct {
		Limits struct {
			RotationIntervals []int `json:"rotation_intervals"`
		} `json:"limits"`
		Keys []rotationKey `json:"keys"`
	}

	l := decodeBody[list](t, s.admin(t, http.MethodGet, "/api/v1/keys", "", nil))
	got := map[string]string{}

	for _, k := range l.Keys {
		got[k.Name] = k.String()
	}

	expect(t, "intervals offered", l.Limits.RotationIntervals, []int{30, 90, 180})
	expect(t, "keys", got, map[string]string{
		"legacy":   "foreign interval=none due_at=none due=false beyond=true",
		"team-a":   "active interval=none due_at=none due=false beyond=false",
		"team-old": "active interval=90 due_at=2026-12-01T10:00:00Z due=true beyond=true",
	})

	detail := decodeBody[struct {
		Key rotationKey `json:"key"`
	}](t, s.admin(t, http.MethodGet, "/api/v1/keys/team-old", "", nil))
	expect(t, "detail", detail.Key, "active interval=90 due_at=2026-12-01T10:00:00Z due=true beyond=true")

	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(NewRotationCollector(s.deps))

	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}

	samples := map[string]float64{}

	for _, f := range families {
		for _, m := range f.GetMetric() {
			samples[f.GetName()+" "+m.GetLabel()[0].GetValue()] = m.GetGauge().GetValue()
		}
	}

	expect(t, "gauge", samples, map[string]float64{"keys_rotation_due default": 1, "keys_rotation_due staging": 0})
}

package keysapi

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

type alertsResponse struct {
	Key struct {
		ResourceVersion string `json:"resource_version"`
		Alerts          *struct {
			Channel          string `json:"channel"`
			BudgetThresholds []int  `json:"budget_thresholds"`
		} `json:"alerts"`
	} `json:"key"`
}

func TestKeyAlerts(t *testing.T) {
	t.Parallel()

	s := newServer(t)

	limits := decodeBody[struct {
		Limits struct {
			AlertChannels   []string `json:"alert_channels"`
			AlertThresholds []int    `json:"alert_budget_thresholds"`
		} `json:"limits"`
	}](t, s.admin(t, http.MethodGet, "/api/v1/keys", "", nil)).Limits
	expect(t, "limits", []any{limits.AlertChannels, limits.AlertThresholds}, []any{[]string{"team", "billing"}, []int{75, 100}})

	body := strings.TrimSuffix(fmt.Sprintf(createBody, "team-a"), "}") + `,"alerts":{"channel":"team","budget_thresholds":[50,90]}}`

	w := s.admin(t, http.MethodPost, "/api/v1/keys", body, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}

	created := decodeBody[alertsResponse](t, w)
	expect(t, "created", *created.Key.Alerts, struct {
		Channel          string `json:"channel"`
		BudgetThresholds []int  `json:"budget_thresholds"`
	}{"team", []int{50, 90}})

	w = s.admin(t, http.MethodPatch, "/api/v1/keys/team-a", `{"alerts":{"channel":""},"reason":"quiet"}`,
		map[string]string{"If-Match": `"` + created.Key.ResourceVersion + `"`})
	if w.Code != http.StatusOK {
		t.Fatalf("edit: %d %s", w.Code, w.Body)
	}

	if got := decodeBody[alertsResponse](t, w).Key.Alerts; got != nil {
		t.Errorf("alerts after stopping them = %+v, want null", got)
	}

	if !strings.Contains(w.Body.String(), `"alerts":null`) {
		t.Errorf("edited key %s, want alerts null", w.Body)
	}

	refused := strings.TrimSuffix(fmt.Sprintf(createBody, "team-b"), "}") + `,"alerts":{"channel":"admins"}}`
	w = s.admin(t, http.MethodPost, "/api/v1/keys", refused, nil)
	expect(t, "a channel that is not offered", []any{w.Code, strings.Contains(w.Body.String(), `alerts.channel \"admins\" is not offered`)}, []any{http.StatusBadRequest, true})

	unknown := strings.TrimSuffix(fmt.Sprintf(createBody, "team-c"), "}") + `,"alerts":{"channel":"team","url":"https://example.org"}}`
	w = s.admin(t, http.MethodPost, "/api/v1/keys", unknown, nil)
	expect(t, "an unknown field", w.Code, http.StatusBadRequest)
}

package alertsapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/alerts"
	"github.com/mahauber/agentgateway-portal/internal/identity"
)

var testNow = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

type fakeAlerts struct {
	tested  []string
	history error
}

func (f *fakeAlerts) Channels() []alerts.Channel {
	return []alerts.Channel{
		{Name: "team", Type: alerts.Slack, URLFile: "/run/secret/team-url"},
		{Name: "admins", Type: alerts.Webhook, URLFile: "/run/secret/admins-url", SigningKeyFile: "/run/secret/admins-key"},
	}
}

func (f *fakeAlerts) AdminChannel() string {
	return "admins"
}

func (f *fakeAlerts) Test(_ context.Context, name string) (alerts.Entry, error) {
	if name != "team" && name != "admins" {
		return alerts.Entry{}, alerts.ErrUnknownChannel
	}

	f.tested = append(f.tested, name)

	return alerts.Entry{
		ID: 9, Rule: alerts.RuleTest, Subject: name, Month: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Channel: name,
		Status: alerts.StatusFailed, Attempts: 1, Error: "the channel answered 404", Message: "Test message", FirstAt: testNow, LastAt: testNow,
	}, nil
}

func (f *fakeAlerts) History(context.Context, int) ([]alerts.Entry, error) {
	month := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	return []alerts.Entry{
		{
			ID: 5, Rule: alerts.RuleBudgetRequest, Gateway: "default", Subject: "17", Month: month,
			Channel: "admins", Status: alerts.StatusSent, Attempts: 1, Message: "employee1 asks …", FirstAt: testNow, LastAt: testNow,
		},
		{
			ID: 4, Rule: alerts.RuleCostCenterBudget, Gateway: "lab", Subject: alerts.SharedSubject("cost_center", "CC 1=a"), Threshold: 100, Month: month,
			Channel: "team", Status: alerts.StatusSent, Attempts: 1, Message: "The budget Cost centre …", FirstAt: testNow, LastAt: testNow,
		},
		{
			ID: 3, Rule: alerts.RuleOrganisationBudget, Gateway: "default", Subject: alerts.SharedSubject("organisation", "all"), Threshold: 80, Month: month,
			Channel: "admins", Status: alerts.StatusSent, Attempts: 1, Message: "The organisation budget …", FirstAt: testNow, LastAt: testNow,
		},
		{
			ID: 2, Rule: alerts.RuleBudget, Gateway: "default", Subject: "team-a", Threshold: 80, Month: month, Channel: "team",
			Status: alerts.StatusSent, Attempts: 1, Message: "Key team-a …", FirstAt: testNow, LastAt: testNow,
		},
		{
			ID: 1, Rule: alerts.RulePriceLoss, Gateway: "default", Subject: "chat", RealModel: "chat-2", Month: month, Channel: "admins",
			Status: alerts.StatusFailed, Attempts: 3, Error: "post: timeout", Message: "Model chat …", FirstAt: testNow.Add(-time.Hour), LastAt: testNow,
		},
	}, f.history
}

func serve(t *testing.T, a Alerts, method, path string, actor *identity.Actor, csrf bool) *httptest.ResponseRecorder {
	t.Helper()

	mux := http.NewServeMux()
	New(a, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))).Register(mux)

	r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	if actor != nil {
		r = r.WithContext(identity.WithActor(r.Context(), *actor))
	}

	if csrf {
		r.Header.Set(CSRFHeader, "1")
	}

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)

	return w
}

var (
	admin    = &identity.Actor{Name: "admin1", Subject: "sub-admin1", Admin: true}
	employee = &identity.Actor{Name: "employee1", Subject: "sub-employee1"}
)

func TestRoutes_authorization(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		method string
		path   string
		actor  *identity.Actor
		csrf   bool
		want   int
	}{
		{"list anonymous", http.MethodGet, "/api/v1/alerts", nil, false, http.StatusUnauthorized},
		{"list non-admin", http.MethodGet, "/api/v1/alerts", employee, false, http.StatusForbidden},
		{"list admin", http.MethodGet, "/api/v1/alerts", admin, false, http.StatusOK},
		{"test anonymous", http.MethodPost, "/api/v1/alerts/channels/team/test", nil, true, http.StatusUnauthorized},
		{"test non-admin", http.MethodPost, "/api/v1/alerts/channels/team/test", employee, true, http.StatusForbidden},
		{"test without csrf", http.MethodPost, "/api/v1/alerts/channels/team/test", admin, false, http.StatusForbidden},
		{"test admin", http.MethodPost, "/api/v1/alerts/channels/team/test", admin, true, http.StatusOK},
		{"test unknown", http.MethodPost, "/api/v1/alerts/channels/nope/test", admin, true, http.StatusNotFound},
		{"test with get", http.MethodGet, "/api/v1/alerts/channels/team/test", admin, false, http.StatusMethodNotAllowed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := &fakeAlerts{}
			w := serve(t, f, tt.method, tt.path, tt.actor, tt.csrf)

			if w.Code != tt.want {
				t.Errorf("%s %s = %d %s, want %d", tt.method, tt.path, w.Code, w.Body, tt.want)
			}

			if tt.want != http.StatusOK && len(f.tested) > 0 {
				t.Errorf("a refused request sent a test to %v", f.tested)
			}
		})
	}
}

func TestList(t *testing.T) {
	t.Parallel()

	w := serve(t, &fakeAlerts{}, http.MethodGet, "/api/v1/alerts", admin, false)

	want := `{"channels":[{"name":"team","type":"slack","admin":false},{"name":"admins","type":"webhook","admin":true}],` +
		`"alerts":[` +
		`{"id":5,"rule":"budget_request","gateway":"default","key":null,"model":null,"real_model":null,"budget":null,"value":null,"request_id":17,"threshold":null,"month":"2026-12","channel":"admins","status":"sent","attempts":1,"error":null,"message":"employee1 asks …","first_at":"2026-12-16T10:00:00Z","last_at":"2026-12-16T10:00:00Z"},` +
		`{"id":4,"rule":"cost_center_budget","gateway":"lab","key":null,"model":null,"real_model":null,"budget":"cost_center","value":"CC 1=a","request_id":null,"threshold":100,"month":"2026-12","channel":"team","status":"sent","attempts":1,"error":null,"message":"The budget Cost centre …","first_at":"2026-12-16T10:00:00Z","last_at":"2026-12-16T10:00:00Z"},` +
		`{"id":3,"rule":"organisation_budget","gateway":"default","key":null,"model":null,"real_model":null,"budget":"organisation","value":null,"request_id":null,"threshold":80,"month":"2026-12","channel":"admins","status":"sent","attempts":1,"error":null,"message":"The organisation budget …","first_at":"2026-12-16T10:00:00Z","last_at":"2026-12-16T10:00:00Z"},` +
		`{"id":2,"rule":"budget","gateway":"default","key":"team-a","model":null,"real_model":null,"budget":null,"value":null,"request_id":null,"threshold":80,"month":"2026-12","channel":"team","status":"sent","attempts":1,"error":null,"message":"Key team-a …","first_at":"2026-12-16T10:00:00Z","last_at":"2026-12-16T10:00:00Z"},` +
		`{"id":1,"rule":"price_loss","gateway":"default","key":null,"model":"chat","real_model":"chat-2","budget":null,"value":null,"request_id":null,"threshold":null,"month":"2026-12","channel":"admins","status":"failed","attempts":3,"error":"post: timeout","message":"Model chat …","first_at":"2026-12-16T09:00:00Z","last_at":"2026-12-16T10:00:00Z"}]}`

	if got := strings.TrimSpace(w.Body.String()); got != want {
		t.Errorf("body\n%s\nwant\n%s", got, want)
	}

	if strings.Contains(w.Body.String(), "/run/secret") {
		t.Error("the answer shows where a channel's secrets are")
	}

	w = serve(t, &fakeAlerts{history: errors.New("db down")}, http.MethodGet, "/api/v1/alerts", admin, false)
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("without the database = %d, want 503", w.Code)
	}
}

func TestTest(t *testing.T) {
	t.Parallel()

	f := &fakeAlerts{}
	w := serve(t, f, http.MethodPost, "/api/v1/alerts/channels/team/test", admin, true)

	var body struct {
		Alert struct {
			Rule    string  `json:"rule"`
			Channel string  `json:"channel"`
			Status  string  `json:"status"`
			Error   *string `json:"error"`
			Gateway *string `json:"gateway"`
		} `json:"alert"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}

	a := body.Alert
	if a.Rule != "test" || a.Channel != "team" || a.Status != "failed" || a.Error == nil || *a.Error != "the channel answered 404" || a.Gateway != nil {
		t.Errorf("answer = %s", w.Body)
	}

	if len(f.tested) != 1 {
		t.Errorf("tested = %v", f.tested)
	}
}

package alerts

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

type received struct {
	header http.Header
	body   []byte
}

type endpoint struct {
	mu     sync.Mutex
	status int
	answer string
	got    []received
	srv    *httptest.Server
}

func newEndpoint(t *testing.T, status int, answer string) *endpoint {
	t.Helper()

	e := &endpoint{status: status, answer: answer}
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)

		e.mu.Lock()
		e.got = append(e.got, received{header: r.Header.Clone(), body: b})
		e.mu.Unlock()

		w.WriteHeader(e.status)
		_, _ = io.WriteString(w, e.answer)
	}))
	t.Cleanup(e.srv.Close)

	return e
}

func (e *endpoint) requests() []received {
	e.mu.Lock()
	defer e.mu.Unlock()

	return append([]received(nil), e.got...)
}

func writeFile(t *testing.T, name, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func testSender(t *testing.T) *Sender {
	t.Helper()

	s := NewSender(&http.Client{Timeout: 5 * time.Second, CheckRedirect: NoRedirects}, "https://portal.example.org")
	s.now = func() time.Time { return testNow }

	return s
}

var budgetAlert = Alert{
	Rule: RuleBudget, Gateway: "default", Subject: "team-a", Threshold: 80, Month: monthOf(testNow), Channel: "team",
	Currency: "USD", Spend: 8 * money.PerUnit, Budget: 10 * money.PerUnit,
}

func TestSign(t *testing.T) {
	t.Parallel()

	body := []byte(`{"rule":"test"}`)
	sig := Sign([]byte("signing-key"), body)

	if !regexp.MustCompile(`^sha256=[0-9a-f]{64}$`).MatchString(sig) {
		t.Errorf("Sign() = %q, want sha256= and 64 hex digits", sig)
	}

	for _, tt := range []struct {
		key, body, sig string
		ok             bool
	}{
		{"signing-key", `{"rule":"test"}`, sig, true},
		{"other-key", `{"rule":"test"}`, sig, false},
		{"signing-key", `{"rule":"test" }`, sig, false},
		{"signing-key", `{"rule":"test"}`, strings.ToUpper(sig), false},
		{"signing-key", `{"rule":"test"}`, "", false},
	} {
		if got := Verify([]byte(tt.key), []byte(tt.body), tt.sig); got != tt.ok {
			t.Errorf("Verify(%q, %q, %q) = %v, want %v", tt.key, tt.body, tt.sig, got, tt.ok)
		}
	}
}

func TestSign_knownVector(t *testing.T) {
	t.Parallel()

	got := Sign([]byte("key"), []byte("The quick brown fox jumps over the lazy dog"))
	if want := "sha256=f7bc83f430538424b13298e6aa6fb143ef4d59a14946175997479dbc2d1a3cd8"; got != want {
		t.Errorf("Sign() = %q, want %q", got, want)
	}
}

func TestSend_webhook(t *testing.T) {
	t.Parallel()

	e := newEndpoint(t, http.StatusNoContent, "")
	c := Channel{Name: "team", Type: Webhook, URLFile: writeFile(t, "url", e.srv.URL+"/hook"), SigningKeyFile: writeFile(t, "key", "s3cr3t")}

	if err := testSender(t).Send(t.Context(), c, budgetAlert); err != nil {
		t.Fatal(err)
	}

	got := e.requests()
	if len(got) != 1 {
		t.Fatalf("requests = %d, want 1", len(got))
	}

	if !Verify([]byte("s3cr3t"), got[0].body, got[0].header.Get(SignatureHeader)) {
		t.Errorf("signature %q does not verify", got[0].header.Get(SignatureHeader))
	}

	var p map[string]any
	if err := json.Unmarshal(got[0].body, &p); err != nil {
		t.Fatal(err)
	}

	want := map[string]any{
		"rule": "budget", "gateway": "default", "key": "team-a", "channel": "team", "threshold": float64(80),
		"month": "2026-12", "spend": "8.00", "currency": "USD", "monthly_budget": "10.00", "sent_at": "2026-12-16T10:00:00Z",
		"url":  "https://portal.example.org/keys/team-a",
		"text": "Key team-a on gateway default has used 80% of its monthly budget: 8.00 USD of 10.00 USD in December 2026.",
	}

	if g, w := toJSON(t, p), toJSON(t, want); g != w {
		t.Errorf("payload = %s, want %s", g, w)
	}

	if ct := got[0].header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
}

func toJSON(t *testing.T, v any) string {
	t.Helper()

	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

var lossAlert = Alert{Rule: RulePriceLoss, Gateway: "default", Subject: "a<b>&c", UnpricedCalls: 2, FirstUnpriced: testNow, LastPriced: testNow}

func TestSend_slack(t *testing.T) {
	t.Parallel()

	a := lossAlert

	slack := newEndpoint(t, http.StatusOK, "ok")
	if err := testSender(t).Send(t.Context(), Channel{Name: "s", Type: Slack, URLFile: writeFile(t, "url", slack.srv.URL)}, a); err != nil {
		t.Fatal(err)
	}

	var sp struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(slack.requests()[0].body, &sp); err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(sp.Text, "Model a&lt;b&gt;&amp;c on gateway default") || !strings.HasSuffix(sp.Text, " <https://portal.example.org/costs|Open in the portal>") {
		t.Errorf("slack text = %q", sp.Text)
	}

	if h := slack.requests()[0].header.Get(SignatureHeader); h != "" {
		t.Errorf("slack request carries a signature %q", h)
	}
}

func TestSend_teams(t *testing.T) {
	t.Parallel()

	teams := newEndpoint(t, http.StatusAccepted, "")
	if err := testSender(t).Send(t.Context(), Channel{Name: "t", Type: Teams, URLFile: writeFile(t, "url", teams.srv.URL)}, lossAlert); err != nil {
		t.Fatal(err)
	}

	text, err := json.Marshal(lossAlert.Text())
	if err != nil {
		t.Fatal(err)
	}

	want := `{"type":"message","attachments":[{"contentType":"application/vnd.microsoft.card.adaptive","content":{` +
		`"$schema":"http://adaptivecards.io/schemas/adaptive-card.json","type":"AdaptiveCard","version":"1.4",` +
		`"body":[{"type":"RichTextBlock","inlines":[{"type":"TextRun","text":` + string(text) + `}]}],` +
		`"actions":[{"type":"Action.OpenUrl","title":"Open in the portal","url":"https://portal.example.org/costs"}]}}]}`

	var got, expected any
	if err := json.Unmarshal(teams.requests()[0].body, &got); err != nil {
		t.Fatal(err)
	}

	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}

	if g, w := toJSON(t, got), toJSON(t, expected); g != w {
		t.Errorf("teams payload\n%s\nwant\n%s", g, w)
	}
}

func TestSend_failures(t *testing.T) {
	t.Parallel()

	refusing := newEndpoint(t, http.StatusForbidden, "  invalid_token\n  for this hook  ")
	redirecting := httptest.NewServer(http.RedirectHandler("https://elsewhere.example.org/", http.StatusFound))
	t.Cleanup(redirecting.Close)

	secretPath := "/services/T000/B000/do-not-leak"
	urlFile := func(base string) string { return writeFile(t, "url", base+secretPath) }

	tests := []struct {
		name    string
		channel Channel
		want    string
	}{
		{"refused", Channel{Type: Slack, URLFile: urlFile(refusing.srv.URL)}, "the channel answered 403: invalid_token for this hook"},
		{"redirect", Channel{Type: Slack, URLFile: urlFile(redirecting.URL)}, "the channel answered 302"},
		{"unreachable", Channel{Type: Slack, URLFile: urlFile("http://127.0.0.1:1")}, "post: "},
		{"missing url", Channel{Type: Slack, URLFile: filepath.Join(t.TempDir(), "none")}, "the channel's url cannot be read"},
		{"empty url", Channel{Type: Slack, URLFile: writeFile(t, "url", " ")}, "the channel's url is empty"},
		{"missing key", Channel{Type: Webhook, URLFile: urlFile(refusing.srv.URL), SigningKeyFile: filepath.Join(t.TempDir(), "none")}, "the channel's signing key cannot be read"},
		{"bad url", Channel{Type: Teams, URLFile: writeFile(t, "url", "http://[::1"+secretPath)}, "the channel's url is not a valid URL"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := testSender(t).Send(t.Context(), tt.channel, budgetAlert)
			if err == nil || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("Send() = %v, want an error that starts with %q", err, tt.want)
			}

			if strings.Contains(err.Error(), "do-not-leak") || strings.Contains(err.Error(), "T000") {
				t.Errorf("the error shows the channel's URL: %v", err)
			}
		})
	}
}

func TestPayloadOf_budgetRequest(t *testing.T) {
	t.Parallel()

	a := Alert{
		Rule: RuleBudgetRequest, Gateway: "default", Subject: "7", Month: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Channel: "admins", Currency: "EUR", Request: &budgets.RequestJSON{
			ID: 7, Requester: budgets.ActorJSON{Name: "Alice"}, Amount: 5 * money.PerUnit, Reason: "release",
			Target: budgets.TargetJSON{Kind: budgets.TargetKey, Key: "ci"},
		},
	}

	b, err := json.Marshal(PayloadOf(a, "https://portal.example.org", testNow))
	if err != nil {
		t.Fatal(err)
	}

	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}

	want := map[string]any{
		"rule": "budget_request", "request_id": float64(7), "requester": "Alice", "amount": "5.00", "currency": "EUR",
		"reason": "release", "key": "ci", "url": "https://portal.example.org/budgets",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v (body %s)", k, got[k], v, b)
		}
	}
}

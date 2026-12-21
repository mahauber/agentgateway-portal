// Package intake checks who sends an OTLP export request to the journal: a gateway with a bearer
// token whose SHA-256 hash the portal holds, or an OpenTelemetry Collector with a projected
// ServiceAccount token that a TokenReview confirms. Each credential maps to the gateways whose model
// calls it may write; the journal refuses the others (journal.WithGateways).
package intake

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/mahauber/agentgateway-portal/internal/journal"
)

// The kinds of credential.
const (
	KindToken          = "token"
	KindServiceAccount = "serviceaccount"
)

const (
	codeUnauthenticated = 16
	codeUnavailable     = 14
)

// Credential is what a verified sender proves: its kind, its name (the gateway of a token, the
// collector of a ServiceAccount), an ID that tells two of the same name apart (the first twelve hex
// characters of a token's hash, the namespace and name of a ServiceAccount) and the gateways whose
// model calls it may write.
type Credential struct {
	Kind     string
	Name     string
	ID       string
	Gateways []string
}

func (c Credential) key() string {
	return c.Kind + "/" + c.Name + "/" + c.ID
}

// Guard checks the bearer token of every export request. With Enforce it answers 401 to a request
// without a known credential, 503 when a TokenReview could not be made, and restricts the journal
// to the credential's gateways; without it, it only counts, passes every request on and lets the
// journal count the calls of other gateways (journal.ObserveGateways). Tokens or
// Accounts may be nil. Create it with NewGuard.
type Guard struct {
	tokens   *Tokens
	accounts *ServiceAccounts
	enforce  bool
	log      *slog.Logger
	now      func() time.Time

	mu           sync.Mutex
	lastUsed     map[string]time.Time
	missing      uint64
	unknown      uint64
	reviewFailed uint64
	reviewBusy   uint64
}

// NewGuard returns a Guard over tokens and accounts, either of which may be nil.
func NewGuard(tokens *Tokens, accounts *ServiceAccounts, enforce bool, log *slog.Logger) *Guard {
	return &Guard{tokens: tokens, accounts: accounts, enforce: enforce, log: log, now: time.Now, lastUsed: map[string]time.Time{}}
}

// Wrap returns next behind the check.
func (g *Guard) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cred, status := g.check(r)
		if status != 0 {
			if g.enforce {
				refuse(w, status)

				return
			}

			next.ServeHTTP(w, r)

			return
		}

		if g.enforce {
			r = r.WithContext(journal.WithGateways(r.Context(), cred.key(), cred.Gateways))
		} else {
			r = r.WithContext(journal.ObserveGateways(r.Context(), cred.key(), cred.Gateways))
		}

		next.ServeHTTP(w, r)
	})
}

func (g *Guard) check(r *http.Request) (Credential, int) {
	token, ok := bearer(r.Header.Get("Authorization"))
	if !ok {
		g.count(&g.missing)

		return Credential{}, http.StatusUnauthorized
	}

	if g.tokens != nil {
		if cred, ok := g.tokens.Verify(token); ok {
			g.used(cred)

			return cred, 0
		}
	}

	if g.accounts != nil {
		cred, ok, err := g.accounts.Verify(r.Context(), token)
		if errors.Is(err, ErrBusy) {
			g.count(&g.reviewBusy)

			return Credential{}, http.StatusServiceUnavailable
		}

		if err != nil {
			g.count(&g.reviewFailed)
			g.log.WarnContext(r.Context(), "export request not checked", "error", err)

			return Credential{}, http.StatusServiceUnavailable
		}

		if ok {
			g.used(cred)

			return cred, 0
		}
	}

	g.count(&g.unknown)

	return Credential{}, http.StatusUnauthorized
}

func (g *Guard) count(n *uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()

	*n++
}

func (g *Guard) used(c Credential) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.lastUsed[c.key()] = g.now()
}

func bearer(header string) (string, bool) {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}

	token = strings.TrimSpace(token)

	return token, token != "" && !strings.ContainsAny(token, " \t")
}

func refuse(w http.ResponseWriter, status int) {
	code, msg := uint64(codeUnauthenticated), "a known bearer token is required"
	if status == http.StatusServiceUnavailable {
		code, msg = codeUnavailable, "the credential could not be checked"
	} else {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}

	b := protowire.AppendTag(nil, 1, protowire.VarintType)
	b = protowire.AppendVarint(b, code)
	b = protowire.AppendTag(b, 2, protowire.BytesType)
	b = protowire.AppendString(b, msg)

	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

var (
	modeDesc = prometheus.NewDesc("journal_intake_auth_mode",
		"1 for the mode of the OTLP intake's credential check: enforce refuses requests without a known credential, observe only counts them.",
		[]string{"mode"}, nil)
	unauthenticatedDesc = prometheus.NewDesc("journal_intake_unauthenticated_total",
		"Export requests without a bearer token (missing) or with one that no credential matches (unknown); refused with 401 in the mode enforce.",
		[]string{"reason"}, nil)
	reviewErrorsDesc = prometheus.NewDesc("journal_intake_review_errors_total",
		"Export requests whose ServiceAccount token could not be checked, because a TokenReview failed or timed out (failed) or every review slot was taken (busy); refused with 503 in the mode enforce.",
		[]string{"reason"}, nil)
	fallbacksDesc = prometheus.NewDesc("journal_intake_review_fallbacks_total",
		"Export requests whose ServiceAccount token was accepted on an earlier passed TokenReview, before the token expired, because every review slot was taken.",
		nil, nil)
	tokenHashesDesc = prometheus.NewDesc("journal_intake_token_hashes",
		"Token hashes this pod has loaded per gateway; a reload that would leave a gateway that had one without any is refused.",
		[]string{"gateway"}, nil)
	lastUsedDesc = prometheus.NewDesc("journal_intake_credential_last_used_timestamp_seconds",
		"Unix time this pod last accepted an export request with the credential, 0 before the first; one series per loaded token hash and configured collector.",
		[]string{"kind", "name", "id"}, nil)
)

// Describe sends the descriptions of the Guard's metrics.
func (g *Guard) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{modeDesc, unauthenticatedDesc, reviewErrorsDesc, fallbacksDesc, tokenHashesDesc, lastUsedDesc} {
		ch <- d
	}
}

// Collect sends the Guard's metrics.
func (g *Guard) Collect(ch chan<- prometheus.Metric) {
	mode := "observe"
	if g.enforce {
		mode = "enforce"
	}

	var creds []Credential
	if g.tokens != nil {
		creds = append(creds, g.tokens.Credentials()...)
	}

	if g.accounts != nil {
		creds = append(creds, g.accounts.Credentials()...)
	}

	g.mu.Lock()
	missing, unknown, reviewFailed, reviewBusy := g.missing, g.unknown, g.reviewFailed, g.reviewBusy
	last := make([]float64, len(creds))

	for i, c := range creds {
		if t, ok := g.lastUsed[c.key()]; ok {
			last[i] = float64(t.Unix())
		}
	}
	g.mu.Unlock()

	for _, m := range []prometheus.Metric{
		prometheus.MustNewConstMetric(modeDesc, prometheus.GaugeValue, 1, mode),
		prometheus.MustNewConstMetric(unauthenticatedDesc, prometheus.CounterValue, float64(missing), "missing"),
		prometheus.MustNewConstMetric(unauthenticatedDesc, prometheus.CounterValue, float64(unknown), "unknown"),
		prometheus.MustNewConstMetric(reviewErrorsDesc, prometheus.CounterValue, float64(reviewFailed), "failed"),
		prometheus.MustNewConstMetric(reviewErrorsDesc, prometheus.CounterValue, float64(reviewBusy), "busy"),
	} {
		ch <- m
	}

	if g.accounts != nil {
		ch <- prometheus.MustNewConstMetric(fallbacksDesc, prometheus.CounterValue, float64(g.accounts.Fallbacks()))
	}

	if g.tokens != nil {
		for gateway, n := range g.tokens.Counts() {
			ch <- prometheus.MustNewConstMetric(tokenHashesDesc, prometheus.GaugeValue, float64(n), gateway)
		}
	}

	seen := map[string]bool{}

	for i, c := range creds {
		if seen[c.key()] {
			continue
		}

		seen[c.key()] = true
		ch <- prometheus.MustNewConstMetric(lastUsedDesc, prometheus.GaugeValue, last[i], c.Kind, c.Name, c.ID)
	}
}

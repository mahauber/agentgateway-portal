package intake

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
)

var jwtHeader = base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256"}`))

var testNow = time.Date(2026, time.December, 17, 10, 0, 0, 0, time.UTC)

func saToken(t *testing.T, namespace, name string, exp time.Time, nonce string) string {
	t.Helper()

	claims := map[string]any{"sub": saPrefix + namespace + ":" + name, "nonce": nonce}
	if !exp.IsZero() {
		claims["exp"] = exp.Unix()
	}

	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}

	return jwtHeader + "." + base64.RawURLEncoding.EncodeToString(payload) + ".c2lnbmF0dXJl"
}

type fakeCluster struct {
	mu      sync.Mutex
	valid   map[string]authenticationv1.TokenReviewStatus
	err     error
	reviews []authenticationv1.TokenReviewSpec
}

func (f *fakeCluster) review(_ context.Context, r *authenticationv1.TokenReview) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.reviews = append(f.reviews, r.Spec)
	if f.err != nil {
		return f.err
	}

	r.Status = f.valid[r.Spec.Token]

	return nil
}

func (f *fakeCluster) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.reviews)
}

func passed(username string, audiences ...string) authenticationv1.TokenReviewStatus {
	return authenticationv1.TokenReviewStatus{
		Authenticated: true, User: authenticationv1.UserInfo{Username: username}, Audiences: audiences,
	}
}

var collectors = []Collector{
	{Name: "local", Namespace: "otel", ServiceAccount: "collector", Gateways: []string{"default"}},
	{Name: "staging", Cluster: "staging", Namespace: "otel", ServiceAccount: "relay", Gateways: []string{"staging", "lab"}},
}

func newAccounts(t *testing.T, own, staging *fakeCluster) *ServiceAccounts {
	t.Helper()

	s, err := NewServiceAccounts("agentgateway-portal", collectors, map[string]Reviewer{"": own.review, "staging": staging.review})
	if err != nil {
		t.Fatal(err)
	}

	s.now = func() time.Time { return testNow }

	return s
}

func TestNewServiceAccounts_needsAReviewerPerCluster(t *testing.T) {
	t.Parallel()

	if _, err := NewServiceAccounts("a", collectors, map[string]Reviewer{"": (&fakeCluster{}).review}); err == nil || !strings.Contains(err.Error(), `cluster "staging"`) {
		t.Errorf("NewServiceAccounts() error = %v, want one naming the cluster staging", err)
	}
}

func TestServiceAccounts_Verify(t *testing.T) {
	t.Parallel()

	exp := testNow.Add(time.Hour)
	local := saToken(t, "otel", "collector", exp, "1")
	relay := saToken(t, "otel", "relay", exp, "2")
	wrongAudience := saToken(t, "otel", "collector", exp, "3")
	otherUser := saToken(t, "otel", "collector", exp, "4")
	refused := saToken(t, "otel", "collector", exp, "5")
	stranger := saToken(t, "kube-system", "default", exp, "6")

	own := &fakeCluster{valid: map[string]authenticationv1.TokenReviewStatus{
		local:         passed("system:serviceaccount:otel:collector", "agentgateway-portal"),
		wrongAudience: passed("system:serviceaccount:otel:collector", "kubernetes"),
		otherUser:     passed("system:serviceaccount:otel:intruder", "agentgateway-portal"),
		relay:         passed("system:serviceaccount:otel:relay", "agentgateway-portal"),
	}}
	staging := &fakeCluster{valid: map[string]authenticationv1.TokenReviewStatus{
		relay: passed("system:serviceaccount:otel:relay", "agentgateway-portal"),
	}}
	s := newAccounts(t, own, staging)

	tests := []struct {
		name     string
		token    string
		expected string
		gateways []string
	}{
		{name: "collector in the own cluster", token: local, expected: "serviceaccount/local/otel/collector", gateways: []string{"default"}},
		{name: "collector in another cluster", token: relay, expected: "serviceaccount/staging/otel/relay", gateways: []string{"staging", "lab"}},
		{name: "token for another audience", token: wrongAudience},
		{name: "review of another user", token: otherUser},
		{name: "token the cluster refuses", token: refused},
		{name: "ServiceAccount of no collector", token: stranger},
		{name: "not a JWT", token: "opaque-token"},
		{name: "JWT without a ServiceAccount", token: jwtHeader + "." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"alice"}`)) + ".c2ln"},
		{name: "payload that is not base64", token: "a.%%%.c"},
	}

	t.Run("tokens", func(t *testing.T) {
		t.Parallel()

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				got, ok, err := s.Verify(t.Context(), tt.token)
				if err != nil {
					t.Fatal(err)
				}

				if ok != (tt.expected != "") || (ok && (got.key() != tt.expected || !slices.Equal(got.Gateways, tt.gateways))) {
					t.Errorf("Verify() = %+v, %v; want %q for %v", got, ok, tt.expected, tt.gateways)
				}
			})
		}
	})

	t.Cleanup(func() { checkReviews(t, own, staging, relay, stranger) })
}

func checkReviews(t *testing.T, own, staging *fakeCluster, relay, stranger string) {
	t.Helper()

	for _, spec := range append(slices.Clone(own.reviews), staging.reviews...) {
		if !slices.Equal(spec.Audiences, []string{"agentgateway-portal"}) {
			t.Errorf("review asked for the audiences %v, want [agentgateway-portal]", spec.Audiences)
		}

		if spec.Token == stranger || !strings.Contains(spec.Token, ".") {
			t.Errorf("token %q of no collector was reviewed", spec.Token)
		}
	}

	for _, spec := range own.reviews {
		if spec.Token == relay {
			t.Error("the token of the collector in the cluster staging was reviewed in the own cluster")
		}
	}

	if staging.count() != 1 {
		t.Errorf("the cluster staging reviewed %d tokens, want 1", staging.count())
	}
}

func TestServiceAccounts_Verify_reviewFails(t *testing.T) {
	t.Parallel()

	own := &fakeCluster{err: errors.New("connection refused")}
	s := newAccounts(t, own, &fakeCluster{})

	if _, ok, err := s.Verify(t.Context(), saToken(t, "otel", "collector", time.Time{}, "1")); ok || err == nil {
		t.Errorf("Verify() = %v, %v; want an error", ok, err)
	}
}

func TestServiceAccounts_Verify_caches(t *testing.T) {
	t.Parallel()

	short := testNow.Add(20 * time.Second)
	long := testNow.Add(time.Hour)
	tokens := map[string]string{"short": saToken(t, "otel", "collector", short, "s"), "long": saToken(t, "otel", "collector", long, "l")}
	own := &fakeCluster{valid: map[string]authenticationv1.TokenReviewStatus{}}

	for _, token := range tokens {
		own.valid[token] = passed("system:serviceaccount:otel:collector", "agentgateway-portal")
	}

	s := newAccounts(t, own, &fakeCluster{})
	now := testNow
	s.now = func() time.Time { return now }

	steps := []struct {
		after   time.Duration
		token   string
		reviews int
	}{
		{after: 0, token: "long", reviews: 1},
		{after: 30 * time.Second, token: "long", reviews: 1},
		{after: 61 * time.Second, token: "long", reviews: 2},
		{after: 0, token: "short", reviews: 3},
		{after: 10 * time.Second, token: "short", reviews: 3},
		{after: 21 * time.Second, token: "short", reviews: 4},
	}

	for i, st := range steps {
		now = testNow.Add(st.after)

		if _, ok, err := s.Verify(t.Context(), tokens[st.token]); !ok || err != nil {
			t.Fatalf("step %d: Verify() = %v, %v", i, ok, err)
		}

		if n := own.count(); n != st.reviews {
			t.Errorf("step %d (%s after %s): %d reviews, want %d", i, st.token, st.after, n, st.reviews)
		}
	}
}

func TestServiceAccounts_Verify_cachesRefusals(t *testing.T) {
	t.Parallel()

	own := &fakeCluster{valid: map[string]authenticationv1.TokenReviewStatus{}}
	s := newAccounts(t, own, &fakeCluster{})
	now := testNow
	s.now = func() time.Time { return now }
	forged := saToken(t, "otel", "collector", time.Time{}, "forged")

	for i, after := range []time.Duration{0, 30 * time.Second, 61 * time.Second} {
		now = testNow.Add(after)

		if _, ok, err := s.Verify(t.Context(), forged); ok || err != nil {
			t.Fatalf("step %d: Verify() = %v, %v; want a refusal", i, ok, err)
		}
	}

	if n := own.count(); n != 2 {
		t.Errorf("%d reviews, want 2: one refusal cached for a minute", n)
	}
}

func accountsWith(t *testing.T, own Reviewer) *ServiceAccounts {
	t.Helper()

	s, err := NewServiceAccounts("agentgateway-portal", collectors, map[string]Reviewer{"": own, "staging": (&fakeCluster{}).review})
	if err != nil {
		t.Fatal(err)
	}

	return s
}

type peak struct {
	inFlight atomic.Int32
	most     atomic.Int32
}

func (p *peak) enter() {
	n := p.inFlight.Add(1)

	for {
		m := p.most.Load()
		if n <= m || p.most.CompareAndSwap(m, n) {
			return
		}
	}
}

func (p *peak) leave() {
	p.inFlight.Add(-1)
}

type blockingCluster struct {
	peak

	release chan struct{}
	started chan struct{}
}

func (b *blockingCluster) review(ctx context.Context, r *authenticationv1.TokenReview) error {
	b.enter()
	defer b.leave()

	b.started <- struct{}{}

	select {
	case <-b.release:
	case <-ctx.Done():
		return ctx.Err()
	}

	r.Status = authenticationv1.TokenReviewStatus{}

	return nil
}

func TestServiceAccounts_Verify_busyAtOnce(t *testing.T) {
	t.Parallel()

	own := &blockingCluster{release: make(chan struct{}), started: make(chan struct{}, maxReviews)}
	s := accountsWith(t, own.review)

	var wg sync.WaitGroup

	for i := range maxReviews {
		wg.Go(func() {
			_, _, _ = s.Verify(t.Context(), saToken(t, "otel", "collector", time.Time{}, fmt.Sprint("held-", i)))
		})
	}

	for range maxReviews {
		<-own.started
	}

	start := time.Now()
	_, ok, err := s.Verify(t.Context(), saToken(t, "otel", "collector", time.Time{}, "late"))

	if ok || !errors.Is(err, ErrBusy) || time.Since(start) > time.Second {
		t.Errorf("Verify() with every slot taken = %v, %v after %s; want ErrBusy at once", ok, err, time.Since(start))
	}

	close(own.release)
	wg.Wait()
}

func TestServiceAccounts_Verify_timeout(t *testing.T) {
	t.Parallel()

	own := &blockingCluster{release: make(chan struct{}), started: make(chan struct{}, 1)}
	s := accountsWith(t, own.review)

	s.timeout = 50 * time.Millisecond

	_, ok, err := s.Verify(t.Context(), saToken(t, "otel", "collector", time.Time{}, "hangs"))
	if ok || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Verify() of a review that never answers = %v, %v; want the deadline", ok, err)
	}
}

type floodCluster struct {
	peak

	genuine string
}

func (f *floodCluster) review(_ context.Context, r *authenticationv1.TokenReview) error {
	f.enter()
	defer f.leave()

	time.Sleep(time.Millisecond)

	if r.Spec.Token == f.genuine {
		r.Status = passed("system:serviceaccount:otel:collector", "agentgateway-portal")
	}

	return nil
}

func TestServiceAccounts_Verify_flood(t *testing.T) {
	t.Parallel()

	genuine := saToken(t, "otel", "collector", time.Time{}, "genuine")
	own := &floodCluster{genuine: genuine}
	s := accountsWith(t, own.review)

	ctx, stop := context.WithCancel(t.Context())

	var wg sync.WaitGroup

	for w := range 32 {
		wg.Go(func() {
			for i := 0; ctx.Err() == nil; i++ {
				_, _, _ = s.Verify(ctx, saToken(t, "otel", "collector", time.Time{}, fmt.Sprintf("forged-%d-%d", w, i)))
			}
		})
	}

	deadline := time.Now().Add(5 * time.Second)

	var (
		ok    bool
		tries int
		err   error
	)

	for !ok && time.Now().Before(deadline) {
		tries++

		_, ok, err = s.Verify(t.Context(), genuine)
		if err != nil && !errors.Is(err, ErrBusy) {
			t.Fatalf("Verify() of the collector's token = %v", err)
		}

		if !ok {
			time.Sleep(10 * time.Millisecond)
		}
	}

	stop()
	wg.Wait()

	if !ok {
		t.Errorf("the collector was not reviewed within 5 s of retries under the flood (%d tries)", tries)
	}

	if n := own.most.Load(); n > maxReviews {
		t.Errorf("%d reviews ran at once, want at most %d", n, maxReviews)
	}
}

func occupySlots(t *testing.T, s *ServiceAccounts, held <-chan struct{}) *sync.WaitGroup {
	t.Helper()

	var wg sync.WaitGroup

	for i := range maxReviews {
		wg.Go(func() {
			_, _, _ = s.Verify(t.Context(), saToken(t, "otel", "collector", time.Time{}, fmt.Sprint("forged-", i)))
		})
	}

	for range maxReviews {
		<-held
	}

	return &wg
}

func TestServiceAccounts_Verify_fallsBackWhileBusy(t *testing.T) {
	t.Parallel()

	genuine := saToken(t, "otel", "collector", testNow.Add(time.Hour), "genuine")
	unseen := saToken(t, "otel", "collector", testNow.Add(time.Hour), "unseen")
	hold := make(chan struct{})
	held := make(chan struct{}, maxReviews)

	var holding atomic.Bool

	s := accountsWith(t, func(ctx context.Context, r *authenticationv1.TokenReview) error {
		if !holding.Load() && r.Spec.Token == genuine {
			r.Status = passed("system:serviceaccount:otel:collector", "agentgateway-portal")

			return nil
		}

		held <- struct{}{}

		select {
		case <-hold:
		case <-ctx.Done():
		}

		return nil
	})
	now := testNow
	s.now = func() time.Time { return now }

	if _, ok, err := s.Verify(t.Context(), genuine); !ok || err != nil {
		t.Fatalf("first Verify() = %v, %v", ok, err)
	}

	holding.Store(true)

	wg := occupySlots(t, s, held)

	steps := []struct {
		name  string
		after time.Duration
		token string
		ok    bool
	}{
		{name: "after the minute of the cache, while busy", after: 2 * time.Minute, token: genuine, ok: true},
		{name: "a token never reviewed, while busy", after: 2 * time.Minute, token: unseen},
		{name: "after the token expired, while busy", after: time.Hour, token: genuine},
	}

	for _, st := range steps {
		now = testNow.Add(st.after)

		_, ok, err := s.Verify(t.Context(), st.token)
		if ok != st.ok || (!ok && !errors.Is(err, ErrBusy)) {
			t.Errorf("%s: Verify() = %v, %v; want %v (ErrBusy when refused)", st.name, ok, err, st.ok)
		}
	}

	if n := s.Fallbacks(); n != 1 {
		t.Errorf("Fallbacks() = %d, want 1", n)
	}

	close(hold)
	wg.Wait()
}

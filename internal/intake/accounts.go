package intake

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
)

const (
	maxTokenBytes  = 16 << 10
	reviewCacheTTL = time.Minute
	reviewCacheMax = 1024
	reviewTimeout  = 5 * time.Second
	maxReviews     = 4
	saPrefix       = "system:serviceaccount:"
)

// ErrBusy is returned when every TokenReview slot is taken; the sender should try again.
var ErrBusy = errors.New("token review: every review slot is taken")

// Collector is an OpenTelemetry Collector that relays the access log of Gateways and proves itself
// with a projected token of the ServiceAccount Namespace/ServiceAccount in Cluster, the name of a
// gateway in whose cluster it runs, or empty for the portal's own cluster.
type Collector struct {
	Name           string   `json:"name"`
	Cluster        string   `json:"cluster"`
	Namespace      string   `json:"namespace"`
	ServiceAccount string   `json:"serviceAccount"`
	Gateways       []string `json:"gateways"`
}

// Reviewer creates a TokenReview in one cluster and fills in its status.
type Reviewer func(ctx context.Context, review *authenticationv1.TokenReview) error

// ServiceAccounts checks the projected ServiceAccount tokens of collectors with a TokenReview in the
// collector's cluster, for the audience Audience. At most four reviews run at once, each for at most
// five seconds; a token that finds no free slot gets ErrBusy at once. It caches a passed review for
// a minute, never beyond the token's expiry, and a refused one for a minute, each in a cache of its
// own. While every slot is taken, a token whose earlier review passed is accepted again until it
// expires, counted in Fallbacks. Create it with NewServiceAccounts.
type ServiceAccounts struct {
	audience   string
	collectors []Collector
	reviewers  map[string]Reviewer
	now        func() time.Time
	timeout    time.Duration
	slots      chan struct{}

	fallbacks atomic.Uint64

	mu      sync.Mutex
	passed  map[[sha256.Size]byte]cached
	refused map[[sha256.Size]byte]cached
}

type cached struct {
	credential Credential
	until      time.Time
	keep       time.Time
}

// NewServiceAccounts returns a checker of the collectors' tokens; reviewers holds a Reviewer for
// every cluster a collector names, "" for the portal's own.
func NewServiceAccounts(audience string, collectors []Collector, reviewers map[string]Reviewer) (*ServiceAccounts, error) {
	for _, c := range collectors {
		if _, ok := reviewers[c.Cluster]; !ok {
			return nil, fmt.Errorf("collector %s: no reviewer for the cluster %q", c.Name, c.Cluster)
		}
	}

	return &ServiceAccounts{
		audience: audience, collectors: slices.Clone(collectors), reviewers: reviewers, now: time.Now,
		timeout: reviewTimeout, slots: make(chan struct{}, maxReviews),
		passed: map[[sha256.Size]byte]cached{}, refused: map[[sha256.Size]byte]cached{},
	}, nil
}

// Verify returns the credential of the collector whose ServiceAccount token is token. It returns
// false without asking a cluster when the token names none of the collectors' ServiceAccounts, and
// an error, ErrBusy among them, when a TokenReview could not be made.
func (s *ServiceAccounts) Verify(ctx context.Context, token string) (Credential, bool, error) {
	sub, exp, ok := unverifiedClaims(token)
	if !ok {
		return Credential{}, false, nil
	}

	candidates := slices.DeleteFunc(slices.Clone(s.collectors), func(c Collector) bool {
		return saPrefix+c.Namespace+":"+c.ServiceAccount != sub
	})
	if len(candidates) == 0 {
		return Credential{}, false, nil
	}

	key := sha256.Sum256([]byte(token))
	if c, ok := s.cached(s.passed, key); ok {
		return c, true, nil
	}

	if _, ok := s.cached(s.refused, key); ok {
		return Credential{}, false, nil
	}

	for _, c := range candidates {
		passed, err := s.review(ctx, c, token, sub)
		if errors.Is(err, ErrBusy) {
			if cred, ok := s.reviewedBefore(key); ok {
				s.fallbacks.Add(1)

				return cred, true, nil
			}
		}

		if err != nil {
			return Credential{}, false, err
		}

		if passed {
			cred := c.credential()
			s.remember(s.passed, key, cred, exp)

			return cred, true, nil
		}
	}

	s.remember(s.refused, key, Credential{}, time.Time{})

	return Credential{}, false, nil
}

// Fallbacks returns how many tokens were accepted on an earlier passed review because every
// review slot was taken.
func (s *ServiceAccounts) Fallbacks() uint64 {
	return s.fallbacks.Load()
}

// Credentials lists the credentials of the collectors.
func (s *ServiceAccounts) Credentials() []Credential {
	out := make([]Credential, 0, len(s.collectors))
	for _, c := range s.collectors {
		out = append(out, c.credential())
	}

	return out
}

func (c Collector) credential() Credential {
	return Credential{
		Kind: KindServiceAccount, Name: c.Name, ID: c.Namespace + "/" + c.ServiceAccount, Gateways: slices.Clone(c.Gateways),
	}
}

func (s *ServiceAccounts) review(ctx context.Context, c Collector, token, sub string) (bool, error) {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		return false, ErrBusy
	}

	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	r := &authenticationv1.TokenReview{Spec: authenticationv1.TokenReviewSpec{Token: token, Audiences: []string{s.audience}}}
	if err := s.reviewers[c.Cluster](ctx, r); err != nil {
		return false, fmt.Errorf("token review of collector %s: %w", c.Name, err)
	}

	st := r.Status

	return st.Authenticated && st.User.Username == sub && slices.Contains(st.Audiences, s.audience), nil
}

func (s *ServiceAccounts) cached(cache map[[sha256.Size]byte]cached, key [sha256.Size]byte) (Credential, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	c, ok := cache[key]
	if !ok || !s.now().Before(c.until) {
		return Credential{}, false
	}

	return c.credential, true
}

func (s *ServiceAccounts) reviewedBefore(key [sha256.Size]byte) (Credential, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	c, ok := s.passed[key]
	if !ok || !s.now().Before(c.keep) {
		return Credential{}, false
	}

	return c.credential, true
}

func (s *ServiceAccounts) remember(cache map[[sha256.Size]byte]cached, key [sha256.Size]byte, cred Credential, exp time.Time) {
	now := s.now()

	until := now.Add(reviewCacheTTL)
	if !exp.IsZero() && exp.Before(until) {
		until = exp
	}

	keep := until
	if exp.After(keep) {
		keep = exp
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if len(cache) >= reviewCacheMax {
		for k, c := range cache {
			if !now.Before(c.keep) {
				delete(cache, k)
			}
		}
	}

	if len(cache) < reviewCacheMax {
		cache[key] = cached{credential: cred, until: until, keep: keep}
	}
}

func unverifiedClaims(token string) (string, time.Time, bool) {
	if len(token) > maxTokenBytes {
		return "", time.Time{}, false
	}

	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", time.Time{}, false
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", time.Time{}, false
	}

	var claims struct {
		Sub string `json:"sub"`
		Exp int64  `json:"exp"`
	}

	if err := json.Unmarshal(payload, &claims); err != nil || !strings.HasPrefix(claims.Sub, saPrefix) {
		return "", time.Time{}, false
	}

	var exp time.Time
	if claims.Exp > 0 {
		exp = time.Unix(claims.Exp, 0)
	}

	return claims.Sub, exp, true
}

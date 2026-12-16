package ratelimit

import (
	"context"
	"net"
	"sync"
	"testing"

	rlsv3 "github.com/envoyproxy/go-control-plane/envoy/service/ratelimit/v3"
	"google.golang.org/grpc"
)

type fakeService struct {
	rlsv3.UnimplementedRateLimitServiceServer

	mu   sync.Mutex
	reqs []*rlsv3.RateLimitRequest
	resp *rlsv3.RateLimitResponse
}

func (f *fakeService) ShouldRateLimit(_ context.Context, r *rlsv3.RateLimitRequest) (*rlsv3.RateLimitResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.reqs = append(f.reqs, r)

	return f.resp, nil
}

func serve(t *testing.T, f *fakeService) string {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	srv := grpc.NewServer()
	rlsv3.RegisterRateLimitServiceServer(srv, f)

	go func() { _ = srv.Serve(ln) }()

	t.Cleanup(srv.Stop)

	return ln.Addr().String()
}

func TestCheckAsksWithoutCounting(t *testing.T) {
	t.Parallel()

	f := &fakeService{resp: &rlsv3.RateLimitResponse{
		OverallCode: rlsv3.RateLimitResponse_OK,
		Statuses: []*rlsv3.RateLimitResponse_DescriptorStatus{{
			Code:           rlsv3.RateLimitResponse_OK,
			CurrentLimit:   &rlsv3.RateLimitResponse_RateLimit{RequestsPerUnit: 4000, Unit: rlsv3.RateLimitResponse_RateLimit_MONTH},
			LimitRemaining: 1500,
		}},
	}}
	addr := serve(t, f)

	c := &Client{Target: addr}

	got, err := c.Check(t.Context(), addr, "budgets", []Entry{{"tier", "large"}, {"user", "alice"}})
	if err != nil {
		t.Fatal(err)
	}

	if got.Limit == nil || *got.Limit != 4000 || !got.Monthly || got.Remaining != 1500 || got.OverLimit {
		t.Fatalf("Check() = %+v", got)
	}

	checkRequest(t, f)
}

func checkRequest(t *testing.T, f *fakeService) {
	t.Helper()

	f.mu.Lock()
	defer f.mu.Unlock()

	if len(f.reqs) != 1 {
		t.Fatalf("requests = %d", len(f.reqs))
	}

	r := f.reqs[0]
	d := r.GetDescriptors()[0]

	if r.GetDomain() != "budgets" || d.GetHitsAddend() == nil || d.GetHitsAddend().GetValue() != 0 || d.GetIsNegativeHits() {
		t.Fatalf("request = %v, want the domain and a hits_addend of 0", r)
	}

	if len(d.GetEntries()) != 2 || d.GetEntries()[1].GetKey() != "user" || d.GetEntries()[1].GetValue() != "alice" {
		t.Fatalf("entries = %v", d.GetEntries())
	}
}

func TestCheckWithoutLimit(t *testing.T) {
	t.Parallel()

	f := &fakeService{resp: &rlsv3.RateLimitResponse{
		OverallCode: rlsv3.RateLimitResponse_OK,
		Statuses:    []*rlsv3.RateLimitResponse_DescriptorStatus{{Code: rlsv3.RateLimitResponse_OK}},
	}}
	addr := serve(t, f)

	got, err := (&Client{Target: addr}).Check(t.Context(), addr, "budgets", []Entry{{"tier", "none"}})
	if err != nil {
		t.Fatal(err)
	}

	if got.Limit != nil {
		t.Fatalf("Check() = %+v, want no limit", got)
	}
}

func TestAddressesResolveEveryReplica(t *testing.T) {
	t.Parallel()

	c := &Client{
		Target: "ratelimit.ai-gateway.svc:8081",
		Lookup: func(_ context.Context, host string) ([]string, error) {
			if host != "ratelimit.ai-gateway.svc" {
				t.Errorf("host = %q", host)
			}

			return []string{"10.0.0.9", "10.0.0.2"}, nil
		},
	}

	got, err := c.Addresses(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 2 || got[0] != "10.0.0.2:8081" || got[1] != "10.0.0.9:8081" {
		t.Fatalf("Addresses() = %v", got)
	}
}

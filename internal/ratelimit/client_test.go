package ratelimit

import (
	"context"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"

	rlsv3 "github.com/envoyproxy/go-control-plane/envoy/service/ratelimit/v3"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

type fakeService struct {
	rlsv3.UnimplementedRateLimitServiceServer

	mu   sync.Mutex
	reqs []*rlsv3.RateLimitRequest
	resp *rlsv3.RateLimitResponse
	echo bool
}

func (f *fakeService) ShouldRateLimit(_ context.Context, r *rlsv3.RateLimitRequest) (*rlsv3.RateLimitResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.reqs = append(f.reqs, r)

	if !f.echo {
		return f.resp, nil
	}

	out := &rlsv3.RateLimitResponse{}

	for _, d := range r.GetDescriptors() {
		n, _ := strconv.ParseUint(d.GetEntries()[0].GetValue(), 10, 32)
		out.Statuses = append(out.Statuses, &rlsv3.RateLimitResponse_DescriptorStatus{
			CurrentLimit:   &rlsv3.RateLimitResponse_RateLimit{RequestsPerUnit: uint32(n), Unit: rlsv3.RateLimitResponse_RateLimit_MONTH},
			LimitRemaining: uint32(n),
		})
	}

	return out, nil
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

func TestCheckManyAsksInFewRequests(t *testing.T) {
	t.Parallel()

	f := &fakeService{echo: true}
	addr := serve(t, f)

	descriptors := make([][]Entry, 2500)
	for i := range descriptors {
		descriptors[i] = []Entry{{"cost_center", strconv.Itoa(i)}}
	}

	got, err := (&Client{Target: addr}).CheckMany(t.Context(), addr, "budgets", descriptors)
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != len(descriptors) {
		t.Fatalf("answers = %d", len(got))
	}

	for i, a := range got {
		if a.Limit == nil || int(*a.Limit) != i {
			t.Fatalf("answer %d = %+v, want the answers in the order of the descriptors", i, a)
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if len(f.reqs) != 3 || len(f.reqs[0].GetDescriptors()) != MaxDescriptorsPerRequest {
		t.Fatalf("requests = %d, want 3 of at most %d descriptors", len(f.reqs), MaxDescriptorsPerRequest)
	}
}

func TestCheckManyKeepsRequestsSmall(t *testing.T) {
	t.Parallel()

	f := &fakeService{echo: true}
	addr := serve(t, f)

	long := strings.Repeat("x", 2000)
	descriptors := make([][]Entry, 900)

	for i := range descriptors {
		descriptors[i] = []Entry{{"cost_center", strconv.Itoa(i)}, {"user", long}, {"tier", long}}
	}

	got, err := (&Client{Target: addr}).CheckMany(t.Context(), addr, "budgets", descriptors)
	if err != nil || len(got) != len(descriptors) || *got[len(got)-1].Limit != uint32(len(descriptors)-1) {
		t.Fatalf("CheckMany() = %d answers, %v", len(got), err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if len(f.reqs) < 4 {
		t.Fatalf("requests = %d, want the 3.6 MB split into requests of at most %d bytes", len(f.reqs), MaxRequestBytes)
	}

	for i, r := range f.reqs {
		if n := proto.Size(r); n > MaxRequestBytes {
			t.Fatalf("request %d has %d bytes", i, n)
		}
	}
}

func TestReadAndCredit(t *testing.T) {
	t.Parallel()

	limit := uint32(500000)

	tests := []struct {
		name         string
		credit       uint64
		descriptor   Descriptor
		wantHits     uint64
		wantNegative bool
	}{
		{
			name:       "read without an override",
			descriptor: Descriptor{Entries: []Entry{{"tier", "large"}, {"user", "alice"}}},
		},
		{
			name:         "credit with the key's override",
			credit:       4000,
			descriptor:   Descriptor{Entries: []Entry{{"virtual_key", "ci"}}, MonthlyLimit: &limit},
			wantHits:     4000,
			wantNegative: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := &fakeService{resp: &rlsv3.RateLimitResponse{
				Statuses: []*rlsv3.RateLimitResponse_DescriptorStatus{{
					Code:           rlsv3.RateLimitResponse_OK,
					CurrentLimit:   &rlsv3.RateLimitResponse_RateLimit{RequestsPerUnit: 10000, Unit: rlsv3.RateLimitResponse_RateLimit_MONTH},
					LimitRemaining: 6000,
				}},
			}}
			addr := serve(t, f)
			c := &Client{Target: addr}

			var (
				got Answer
				err error
			)

			if tt.credit > 0 {
				got, err = c.Credit(t.Context(), addr, "budgets", tt.descriptor, tt.credit)
			} else {
				got, err = c.Read(t.Context(), addr, "budgets", tt.descriptor)
			}

			if err != nil || got.Limit == nil || got.Remaining != 6000 {
				t.Fatalf("answer = %+v, %v", got, err)
			}

			f.mu.Lock()
			defer f.mu.Unlock()

			d := f.reqs[0].GetDescriptors()[0]
			if d.GetHitsAddend().GetValue() != tt.wantHits || d.GetIsNegativeHits() != tt.wantNegative {
				t.Fatalf("descriptor = %v, want hits %d negative %t", d, tt.wantHits, tt.wantNegative)
			}

			if (tt.descriptor.MonthlyLimit == nil) != (d.GetLimit() == nil) {
				t.Fatalf("limit override = %v", d.GetLimit())
			}

			if o := d.GetLimit(); o != nil && (o.GetRequestsPerUnit() != limit || o.GetUnit().String() != "MONTH") {
				t.Fatalf("limit override = %v", o)
			}
		})
	}
}

func TestCreditRefusesNothing(t *testing.T) {
	t.Parallel()

	if _, err := (&Client{}).Credit(t.Context(), "127.0.0.1:1", "budgets", Descriptor{}, 0); err == nil {
		t.Fatal("Credit(0) succeeded")
	}

	if _, err := (&Client{}).Debit(t.Context(), "127.0.0.1:1", "budgets", Descriptor{}, 0); err == nil {
		t.Fatal("Debit(0) succeeded")
	}
}

func TestDebitAndReadBeyondTheLimit(t *testing.T) {
	t.Parallel()

	f := &fakeService{echo: true}
	addr := serve(t, f)
	c := &Client{Target: addr}
	d := Uncapped([]Entry{{"tier", "small"}, {"user", "7"}})

	if _, err := c.Debit(t.Context(), addr, "budgets", d, 4000); err != nil {
		t.Fatal(err)
	}

	if _, err := c.ReadMany(t.Context(), addr, "budgets", []Descriptor{d, {Entries: []Entry{{"user", "1"}}}}); err != nil {
		t.Fatal(err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	debit, read, plain := f.reqs[0].GetDescriptors()[0], f.reqs[1].GetDescriptors()[0], f.reqs[1].GetDescriptors()[1]
	if debit.GetHitsAddend().GetValue() != 4000 || debit.GetIsNegativeHits() || debit.GetLimit().GetRequestsPerUnit() != MaxUnits {
		t.Errorf("debit = %v", debit)
	}

	if read.GetHitsAddend() == nil || read.GetHitsAddend().GetValue() != 0 || read.GetLimit().GetUnit().String() != "MONTH" {
		t.Errorf("read = %v, want no hits and the monthly override", read)
	}

	if plain.GetLimit() != nil {
		t.Errorf("read without an override = %v", plain)
	}
}

func TestAnswerCounter(t *testing.T) {
	t.Parallel()

	limit := uint32(100)

	for name, tt := range map[string]struct {
		answer Answer
		want   int64
		ok     bool
	}{
		"below the limit": {Answer{Limit: &limit, Monthly: true, Remaining: 30}, 70, true},
		"above the limit": {Answer{Limit: &limit, Monthly: true, OverLimit: true}, 100, true},
		"no limit":        {Answer{Remaining: 30}, 0, false},
		"by the minute":   {Answer{Limit: &limit, Remaining: 30}, 0, false},
	} {
		if got, ok := tt.answer.Counter(); got != tt.want || ok != tt.ok {
			t.Errorf("%s: Counter() = %d, %t; want %d, %t", name, got, ok, tt.want, tt.ok)
		}
	}
}

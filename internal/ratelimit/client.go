package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	ratelimitv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/common/ratelimit/v3"
	rlsv3 "github.com/envoyproxy/go-control-plane/envoy/service/ratelimit/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// Answer is the service's answer for one descriptor.
type Answer struct {
	// OverLimit reports that the counter stands above the limit.
	OverLimit bool
	// Limit is the limit that applied in requests per unit, absent when none did.
	Limit *uint32
	// Monthly reports that the limit's unit is the month.
	Monthly bool
	// Remaining is what the counter may still take before the limit.
	Remaining uint32
}

// Client asks the rate limit service at Target, host and port, over plaintext gRPC. Lookup resolves
// the host; nil uses net.DefaultResolver.
type Client struct {
	Target  string
	Timeout time.Duration
	Lookup  func(ctx context.Context, host string) ([]string, error)
}

// Addresses returns every address the target's host resolves to with its port, sorted: each
// replica behind a headless Service, or the one address of any other Service.
func (c *Client) Addresses(ctx context.Context) ([]string, error) {
	host, port, err := net.SplitHostPort(c.Target)
	if err != nil {
		return nil, fmt.Errorf("ratelimit: address %q: %w", c.Target, err)
	}

	lookup := c.Lookup
	if lookup == nil {
		lookup = net.DefaultResolver.LookupHost
	}

	ips, err := lookup(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("ratelimit: resolve %s: %w", host, err)
	}

	out := make([]string, 0, len(ips))
	for _, ip := range ips {
		out = append(out, net.JoinHostPort(ip, port))
	}

	slices.Sort(out)

	return out, nil
}

// Check asks the service at addr for the limit of a descriptor with entries in domain without
// counting: the descriptor's hits_addend is 0.
func (c *Client) Check(ctx context.Context, addr, domain string, entries []Entry) (Answer, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return Answer{}, fmt.Errorf("ratelimit: connect %s: %w", addr, err)
	}

	defer func() { _ = conn.Close() }()

	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	d := &ratelimitv3.RateLimitDescriptor{HitsAddend: wrapperspb.UInt64(0)}
	for _, e := range entries {
		d.Entries = append(d.Entries, &ratelimitv3.RateLimitDescriptor_Entry{Key: e.Key, Value: e.Value})
	}

	resp, err := rlsv3.NewRateLimitServiceClient(conn).ShouldRateLimit(ctx, &rlsv3.RateLimitRequest{
		Domain: domain, Descriptors: []*ratelimitv3.RateLimitDescriptor{d},
	})
	if err != nil {
		return Answer{}, fmt.Errorf("ratelimit: ask %s: %w", addr, err)
	}

	statuses := resp.GetStatuses()
	if len(statuses) != 1 {
		return Answer{}, errors.New("ratelimit: answer without the descriptor's status")
	}

	s := statuses[0]
	a := Answer{OverLimit: s.GetCode() == rlsv3.RateLimitResponse_OVER_LIMIT, Remaining: s.GetLimitRemaining()}

	if l := s.GetCurrentLimit(); l != nil {
		n := l.GetRequestsPerUnit()
		a.Limit = &n
		a.Monthly = l.GetUnit() == rlsv3.RateLimitResponse_RateLimit_MONTH
	}

	return a, nil
}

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
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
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

// MaxDescriptorsPerRequest is the most descriptors CheckMany puts into one request.
const MaxDescriptorsPerRequest = 1000

// MaxRequestBytes is the largest encoded request CheckMany sends, unless a single descriptor is
// larger.
const MaxRequestBytes = 1 << 20

// Check asks the service at addr for the limit of a descriptor with entries in domain without
// counting: the descriptor's hits_addend is 0.
func (c *Client) Check(ctx context.Context, addr, domain string, entries []Entry) (Answer, error) {
	answers, err := c.CheckMany(ctx, addr, domain, [][]Entry{entries})
	if err != nil {
		return Answer{}, err
	}

	return answers[0], nil
}

// CheckMany asks the service at addr for the limits of many descriptors in domain without
// counting, over one connection in as few requests as MaxDescriptorsPerRequest and MaxRequestBytes
// allow, each within the timeout; the answers are in the order of descriptors.
func (c *Client) CheckMany(ctx context.Context, addr, domain string, descriptors [][]Entry) ([]Answer, error) {
	list := make([]Descriptor, 0, len(descriptors))
	for _, entries := range descriptors {
		list = append(list, Descriptor{Entries: entries})
	}

	return c.ReadMany(ctx, addr, domain, list)
}

// ReadMany asks as CheckMany does for descriptors that may carry a limit override.
func (c *Client) ReadMany(ctx context.Context, addr, domain string, descriptors []Descriptor) ([]Answer, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("ratelimit: connect %s: %w", addr, err)
	}

	defer func() { _ = conn.Close() }()

	service := rlsv3.NewRateLimitServiceClient(conn)
	out := make([]Answer, 0, len(descriptors))

	for _, req := range requests(domain, descriptors) {
		answers, err := c.ask(ctx, service, addr, req)
		if err != nil {
			return nil, err
		}

		out = append(out, answers...)
	}

	return out, nil
}

func requests(domain string, descriptors []Descriptor) []*rlsv3.RateLimitRequest {
	var (
		out  []*rlsv3.RateLimitRequest
		req  *rlsv3.RateLimitRequest
		size int
	)

	for _, asked := range descriptors {
		d := asked.proto(0, false)
		n := protowire.SizeBytes(proto.Size(d)) + protowire.SizeTag(2)

		if req == nil || len(req.Descriptors) == MaxDescriptorsPerRequest || size+n > MaxRequestBytes {
			req = &rlsv3.RateLimitRequest{Domain: domain}
			size = proto.Size(req)
			out = append(out, req)
		}

		req.Descriptors = append(req.Descriptors, d)
		size += n
	}

	return out
}

// Descriptor is one descriptor as the gateway sends it: its entries and, for a descriptor with a
// limitOverride, the monthly limit the override yields.
type Descriptor struct {
	Entries []Entry
	// MonthlyLimit is the requests per month of the limit override, nil for none.
	MonthlyLimit *uint32
}

// Uncapped returns the descriptor with entries and the largest limit as its override. The counter is
// the one of the entries without an override, since its key does not hold the limit, but the answer
// tells how far it stands also beyond the configured limit (Answer.Counter).
func Uncapped(entries []Entry) Descriptor {
	return Descriptor{Entries: entries, MonthlyLimit: new(uint32(MaxUnits))}
}

// Counter is where the counter stands: the limit less what remains, and the limit for a counter
// above it. It reports false for an answer without a monthly limit.
func (a Answer) Counter() (int64, bool) {
	switch {
	case a.Limit == nil || !a.Monthly:
		return 0, false
	case a.OverLimit:
		return int64(*a.Limit), true
	}

	return int64(*a.Limit) - int64(min(a.Remaining, *a.Limit)), true
}

func (d Descriptor) proto(hits uint64, negative bool) *ratelimitv3.RateLimitDescriptor {
	out := &ratelimitv3.RateLimitDescriptor{HitsAddend: wrapperspb.UInt64(hits), IsNegativeHits: negative}
	for _, e := range d.Entries {
		out.Entries = append(out.Entries, &ratelimitv3.RateLimitDescriptor_Entry{Key: e.Key, Value: e.Value})
	}

	if d.MonthlyLimit != nil {
		out.Limit = &ratelimitv3.RateLimitDescriptor_RateLimitOverride{RequestsPerUnit: *d.MonthlyLimit, Unit: typev3.RateLimitUnit_MONTH}
	}

	return out
}

// Read asks the service at addr for the counter of d in domain without counting: hits_addend 0.
func (c *Client) Read(ctx context.Context, addr, domain string, d Descriptor) (Answer, error) {
	return c.one(ctx, addr, domain, d.proto(0, false))
}

// Credit lowers the counter of d in domain by units at the service at addr: one request with
// is_negative_hits and hits_addend units. The service floors the counter at zero and answers OK
// with what remains after the credit; an answer without a limit matched no counter.
func (c *Client) Credit(ctx context.Context, addr, domain string, d Descriptor, units uint64) (Answer, error) {
	if units == 0 {
		return Answer{}, errors.New("ratelimit: a credit of 0 units")
	}

	return c.one(ctx, addr, domain, d.proto(units, true))
}

// Debit raises the counter of d in domain by units at the service at addr, as a call of that cost
// does.
func (c *Client) Debit(ctx context.Context, addr, domain string, d Descriptor, units uint64) (Answer, error) {
	if units == 0 {
		return Answer{}, errors.New("ratelimit: a debit of 0 units")
	}

	return c.one(ctx, addr, domain, d.proto(units, false))
}

func (c *Client) one(ctx context.Context, addr, domain string, d *ratelimitv3.RateLimitDescriptor) (Answer, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return Answer{}, fmt.Errorf("ratelimit: connect %s: %w", addr, err)
	}

	defer func() { _ = conn.Close() }()

	req := &rlsv3.RateLimitRequest{Domain: domain, Descriptors: []*ratelimitv3.RateLimitDescriptor{d}}

	answers, err := c.ask(ctx, rlsv3.NewRateLimitServiceClient(conn), addr, req)
	if err != nil {
		return Answer{}, err
	}

	return answers[0], nil
}

func (c *Client) ask(ctx context.Context, service rlsv3.RateLimitServiceClient, addr string, req *rlsv3.RateLimitRequest) ([]Answer, error) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	resp, err := service.ShouldRateLimit(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("ratelimit: ask %s: %w", addr, err)
	}

	statuses := resp.GetStatuses()
	if len(statuses) != len(req.GetDescriptors()) {
		return nil, errors.New("ratelimit: answer without a status for each descriptor")
	}

	out := make([]Answer, 0, len(statuses))

	for _, s := range statuses {
		a := Answer{OverLimit: s.GetCode() == rlsv3.RateLimitResponse_OVER_LIMIT, Remaining: s.GetLimitRemaining()}

		if l := s.GetCurrentLimit(); l != nil {
			n := l.GetRequestsPerUnit()
			a.Limit = &n
			a.Monthly = l.GetUnit() == rlsv3.RateLimitResponse_RateLimit_MONTH
		}

		out = append(out, a)
	}

	return out, nil
}

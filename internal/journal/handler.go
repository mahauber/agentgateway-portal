package journal

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"slices"
	"time"

	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const (
	protobufType        = "application/x-protobuf"
	codeInvalidArgument = 3
	codeUnavailable     = 14
)

// Writer records entries and returns how many of them were new, and moves callers to the budget tier
// they were seen in without a call to record (Store.SeeTiers).
type Writer interface {
	Write(ctx context.Context, entries []Entry) (int, error)
	SeeTiers(ctx context.Context, seen []TierSighting) (int, error)
}

// Ingest receives OTLP/HTTP log export requests in protobuf, as the OpenTelemetry Collector's
// otlphttp exporter sends them, and writes the model calls among their records. Create it
// with NewIngest.
type Ingest struct {
	Writer  Writer
	Mapping Mapping
	Metrics *Metrics
	Log     *slog.Logger
	Now     func() time.Time

	limits Limits
	slots  chan struct{}
}

// NewIngest returns an Ingest that maps records with mapping, writes them to w, counts them in
// metrics, logs to log and takes requests within limits. All arguments but limits must be non-nil.
func NewIngest(w Writer, mapping Mapping, metrics *Metrics, log *slog.Logger, limits Limits) *Ingest {
	limits = limits.withDefaults()

	return &Ingest{
		Writer: w, Mapping: mapping, Metrics: metrics, Log: log, Now: time.Now,
		limits: limits, slots: make(chan struct{}, limits.MaxConcurrent),
	}
}

// ServeHTTP answers 200 when every model call of the request is recorded, 200 with an OTLP
// partial success that counts them when some were refused as ReasonGatewayMismatch, 400 for a
// request that cannot be read, 413 for one above the limits, and 503, which the sender retries,
// when the write failed or the intake is busy with other requests.
func (h *Ingest) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		h.Log.WarnContext(r.Context(), "export request refused", "reason", "busy", "limit", h.limits.MaxConcurrent)
		reply(w, http.StatusServiceUnavailable, codeUnavailable, "journal busy")

		return
	}

	req, status, err := h.read(w, r)
	if err != nil {
		reply(w, status, codeInvalidArgument, err.Error())

		return
	}

	s, limited := senderOf(r.Context())
	t := h.decide(req, WindowAt(h.Now()), s, limited)
	entries, ignored := t.entries, t.ignored

	inserted := 0
	if len(entries) > 0 {
		inserted, err = h.Writer.Write(r.Context(), entries)
		if err != nil {
			h.Metrics.failed.Add(uint64(len(entries)))
			h.Log.ErrorContext(r.Context(), "write failed", "entries", len(entries), "error", err)
			reply(w, http.StatusServiceUnavailable, codeUnavailable, "journal unavailable")

			return
		}
	}

	h.seeTiers(r.Context(), t.seen)
	h.Metrics.accepted.Add(uint64(inserted))
	h.Metrics.duplicate.Add(uint64(len(entries) - inserted))
	h.Metrics.unsplit.Add(t.unsplit)
	h.Metrics.unpriced.Add(t.unpriced)
	h.Metrics.mismatchObserved.Add(t.observed)

	for reason, n := range ignored {
		h.Metrics.ignoredOf(reason).Add(n)
	}

	if ignored[ReasonInvalid] > 0 || ignored[ReasonOutOfRange] > 0 || ignored[ReasonTooManyTokens] > 0 {
		h.Log.WarnContext(r.Context(), "records ignored",
			"invalid", ignored[ReasonInvalid], "out_of_range", ignored[ReasonOutOfRange],
			"too_many_tokens", ignored[ReasonTooManyTokens])
	}

	for gateway, count := range t.mismatched {
		if s.observe {
			h.Log.WarnContext(r.Context(), "records written for a gateway the sender may not write for",
				"reason", ReasonGatewayMismatch, "sender", s.name, "gateway", gateway, "records", count)
		}
	}

	if n := ignored[ReasonGatewayMismatch]; n > 0 {
		for gateway, count := range t.mismatched {
			h.Log.WarnContext(r.Context(), "records refused", "reason", ReasonGatewayMismatch,
				"sender", s.name, "gateway", gateway, "records", count)
		}

		partialSuccess(w, n)

		return
	}

	w.Header().Set("Content-Type", protobufType)
	w.WriteHeader(http.StatusOK)
}

type tally struct {
	entries    []Entry
	ignored    map[Reason]uint64
	mismatched map[string]uint64
	observed   uint64
	unsplit    uint64
	unpriced   uint64
	seen       map[tierKey]TierSighting
}

type tierKey struct {
	month           month
	gateway, caller string
}

func (t *tally) see(s *TierSighting, allowed func(gateway string) bool) {
	if s == nil || !allowed(s.Gateway) {
		return
	}

	key := tierKey{monthOf(s.At), s.Gateway, s.Caller}
	if old, ok := t.seen[key]; !ok || old.At.Before(s.At) {
		t.seen[key] = *s
	}
}

func (h *Ingest) seeTiers(ctx context.Context, seen map[tierKey]TierSighting) {
	if len(seen) == 0 {
		return
	}

	if _, err := h.Writer.SeeTiers(ctx, slices.Collect(maps.Values(seen))); err != nil {
		h.Log.ErrorContext(ctx, "budget tiers of refused calls not recorded", "error", err)
	}
}

func (h *Ingest) decide(req *logspb.LogsData, window Window, s sender, limited bool) tally {
	t := tally{entries: []Entry{}, ignored: map[Reason]uint64{}, mismatched: map[string]uint64{}, seen: map[tierKey]TierSighting{}}

	for _, rl := range req.GetResourceLogs() {
		for _, sl := range rl.GetScopeLogs() {
			for _, rec := range sl.GetLogRecords() {
				d := h.Mapping.Decide(rec, rl.GetResource(), window)
				if d.Reason != "" {
					t.ignored[d.Reason]++
					t.see(d.Seen, func(gateway string) bool { return !limited || s.observe || s.allows(gateway) })

					continue
				}

				if limited && !s.allows(d.Entry.Gateway) {
					t.mismatched[d.Entry.Gateway]++

					if !s.observe {
						t.ignored[ReasonGatewayMismatch]++

						continue
					}

					t.observed++
				}

				t.entries = append(t.entries, d.Entry)

				if d.Unsplit {
					t.unsplit++
				}

				if d.Entry.Unpriced {
					t.unpriced++
				}
			}
		}
	}

	return t
}

func (h *Ingest) read(w http.ResponseWriter, r *http.Request) (*logspb.LogsData, int, error) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != protobufType {
		return nil, http.StatusUnsupportedMediaType, errors.New("content type must be " + protobufType)
	}

	limit := h.limits.MaxBodyBytes
	body := io.Reader(http.MaxBytesReader(w, r.Body, int64(limit)))

	switch r.Header.Get("Content-Encoding") {
	case "", "identity":
	case "gzip":
		gz, err := gzip.NewReader(body)
		if err != nil {
			return nil, http.StatusBadRequest, errors.New("body is not gzip")
		}
		defer func() { _ = gz.Close() }()

		body = gz
	default:
		return nil, http.StatusUnsupportedMediaType, errors.New("content encoding must be gzip or none")
	}

	raw, err := io.ReadAll(io.LimitReader(body, int64(limit)+1))
	if err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			return nil, http.StatusRequestEntityTooLarge, fmt.Errorf("body is larger than %d bytes", limit)
		}

		return nil, http.StatusBadRequest, errors.New("body cannot be read")
	}

	if len(raw) > limit {
		return nil, http.StatusRequestEntityTooLarge, fmt.Errorf("body is larger than %d bytes decoded", limit)
	}

	if err := h.limits.count(raw); err != nil {
		if errors.Is(err, errTooMany) {
			return nil, http.StatusRequestEntityTooLarge, err
		}

		return nil, http.StatusBadRequest, err
	}

	req := &logspb.LogsData{}
	if err := proto.Unmarshal(raw, req); err != nil {
		return nil, http.StatusBadRequest, errMalformed
	}

	return req, http.StatusOK, nil
}

func reply(w http.ResponseWriter, httpStatus int, code uint64, message string) {
	b := protowire.AppendTag(nil, 1, protowire.VarintType)
	b = protowire.AppendVarint(b, code)
	b = protowire.AppendTag(b, 2, protowire.BytesType)
	b = protowire.AppendString(b, message)

	w.Header().Set("Content-Type", protobufType)
	w.WriteHeader(httpStatus)
	_, _ = w.Write(b)
}

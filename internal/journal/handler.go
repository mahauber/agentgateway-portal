package journal

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"time"

	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const (
	maxBody             = 16 << 20
	maxDecodedBody      = 64 << 20
	protobufType        = "application/x-protobuf"
	codeInvalidArgument = 3
	codeUnavailable     = 14
)

// Writer records entries and returns how many of them were new.
type Writer interface {
	Write(ctx context.Context, entries []Entry) (int, error)
}

// Ingest receives OTLP/HTTP log export requests in protobuf, as the OpenTelemetry Collector's
// otlphttp exporter sends them, and writes the priced model calls among their records.
type Ingest struct {
	Writer  Writer
	Mapping Mapping
	Metrics *Metrics
	Log     *slog.Logger
	Now     func() time.Time
}

// NewIngest returns an Ingest that maps records with mapping, writes them to w, counts them in
// metrics and logs to log. All arguments must be non-nil.
func NewIngest(w Writer, mapping Mapping, metrics *Metrics, log *slog.Logger) *Ingest {
	return &Ingest{Writer: w, Mapping: mapping, Metrics: metrics, Log: log, Now: time.Now}
}

// ServeHTTP answers 200 when every priced model call of the request is recorded, 400 for a
// request that cannot be read and 503, which the collector retries, when the write failed.
func (h *Ingest) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	req, status, err := read(w, r)
	if err != nil {
		reply(w, status, codeInvalidArgument, err.Error())

		return
	}

	window := WindowAt(h.Now())
	entries := []Entry{}
	ignored := map[Reason]uint64{}
	unsplit := uint64(0)

	for _, rl := range req.GetResourceLogs() {
		for _, sl := range rl.GetScopeLogs() {
			for _, rec := range sl.GetLogRecords() {
				d := h.Mapping.Decide(rec, rl.GetResource(), window)
				if d.Reason != "" {
					ignored[d.Reason]++

					continue
				}

				entries = append(entries, d.Entry)

				if d.Unsplit {
					unsplit++
				}
			}
		}
	}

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

	h.Metrics.accepted.Add(uint64(inserted))
	h.Metrics.duplicate.Add(uint64(len(entries) - inserted))
	h.Metrics.unsplit.Add(unsplit)

	for reason, n := range ignored {
		h.Metrics.ignoredOf(reason).Add(n)
	}

	if ignored[ReasonInvalid] > 0 || ignored[ReasonOutOfRange] > 0 {
		h.Log.WarnContext(r.Context(), "records ignored",
			"invalid", ignored[ReasonInvalid], "out_of_range", ignored[ReasonOutOfRange])
	}

	w.Header().Set("Content-Type", protobufType)
	w.WriteHeader(http.StatusOK)
}

func read(w http.ResponseWriter, r *http.Request) (*logspb.LogsData, int, error) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != protobufType {
		return nil, http.StatusUnsupportedMediaType, errors.New("content type must be " + protobufType)
	}

	body := io.Reader(http.MaxBytesReader(w, r.Body, maxBody))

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

	raw, err := io.ReadAll(io.LimitReader(body, maxDecodedBody+1))
	if err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			return nil, http.StatusRequestEntityTooLarge, fmt.Errorf("body is larger than %d bytes", maxBody)
		}

		return nil, http.StatusBadRequest, errors.New("body cannot be read")
	}

	if len(raw) > maxDecodedBody {
		return nil, http.StatusRequestEntityTooLarge, fmt.Errorf("body is larger than %d bytes decoded", maxDecodedBody)
	}

	req := &logspb.LogsData{}
	if err := proto.Unmarshal(raw, req); err != nil {
		return nil, http.StatusBadRequest, errors.New("body is not an OTLP logs export request")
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

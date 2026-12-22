package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

// Metrics counts the requests of the UI and API listener by route, method and status, next to
// the Go runtime and the process.
type Metrics struct {
	registry *prometheus.Registry
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

// NewMetrics returns a registry with the HTTP, Go and process metrics.
func NewMetrics() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "http_requests_total",
			Help: "Requests to the UI and API listener by route pattern, method and status code.",
		}, []string{"route", "method", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "Time to answer requests to the UI and API listener by route pattern and method.",
			Buckets: prometheus.DefBuckets,
		}, []string{"route", "method"}),
	}

	m.registry.MustRegister(
		m.requests, m.duration,
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	return m
}

// MustRegister adds collectors to the metrics that /metrics serves; it panics on a duplicate.
func (m *Metrics) MustRegister(cs ...prometheus.Collector) {
	m.registry.MustRegister(cs...)
}

type routeKey struct{}

func named(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p, ok := r.Context().Value(routeKey{}).(*string); ok {
			defer func() { *p = r.Pattern }()
		}

		next.ServeHTTP(w, r)
	})
}

var methods = []string{
	http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions,
}

func (m *Metrics) instrument(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		route := new(string)
		r = r.WithContext(context.WithValue(r.Context(), routeKey{}, route))
		rec := &recorder{ResponseWriter: w, status: http.StatusOK}

		defer func() {
			v := recover()
			if v != nil && !rec.wrote {
				rec.status = http.StatusInternalServerError
			}

			name := *route
			if name == "" {
				name = r.Pattern
			}

			if name == "" {
				name = "unmatched"
			}

			method := r.Method
			if !slices.Contains(methods, method) {
				method = "other"
			}

			m.requests.WithLabelValues(name, method, strconv.Itoa(rec.status)).Inc()
			m.duration.WithLabelValues(name, method).Observe(time.Since(start).Seconds())

			if v != nil {
				panic(v)
			}
		}()

		mux.ServeHTTP(rec, r)
	})
}

type textWriter struct {
	header http.Header
	body   bytes.Buffer
}

func (t *textWriter) Header() http.Header         { return t.header }
func (t *textWriter) Write(b []byte) (int, error) { return t.body.Write(b) }
func (t *textWriter) WriteHeader(int)             {}

// textGatherer gathers metrics that another handler writes in the Prometheus text format.
func textGatherer(h http.Handler) prometheus.Gatherer {
	return prometheus.GathererFunc(func() ([]*dto.MetricFamily, error) {
		w := &textWriter{header: http.Header{}}
		h.ServeHTTP(w, &http.Request{Method: http.MethodGet, Header: http.Header{}})

		parser := expfmt.NewTextParser(model.UTF8Validation)

		families, err := parser.TextToMetricFamilies(&w.body)
		if err != nil {
			return nil, fmt.Errorf("server: parse metrics: %w", err)
		}

		out := make([]*dto.MetricFamily, 0, len(families))
		for _, f := range families {
			out = append(out, f)
		}

		return out, nil
	})
}

// Check reports whether a dependency is ready.
type Check func(ctx context.Context) error

// Gate is a Check that fails until Open is called, then passes while every check given to Open
// passes. Its zero value is closed.
type Gate struct {
	checks atomic.Pointer[[]Check]
}

// Open makes the gate pass while every one of checks passes.
func (g *Gate) Open(checks ...Check) {
	g.checks.Store(&checks)
}

// Check fails while the gate is closed, and otherwise with the first check that fails.
func (g *Gate) Check(ctx context.Context) error {
	checks := g.checks.Load()
	if checks == nil {
		return errors.New("server: starting")
	}

	for _, check := range *checks {
		if err := check(ctx); err != nil {
			return err
		}
	}

	return nil
}

// Probes returns the handler of the metrics listener: GET /metrics with m and the metrics more
// writes in the Prometheus text format, GET /healthz while the process runs and GET /readyz while
// every check passes within two seconds.
func Probes(m *Metrics, more http.Handler, checks ...Check) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(prometheus.Gatherers{m.registry, textGatherer(more)}, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		for _, check := range checks {
			if err := check(ctx); err != nil {
				http.Error(w, "not ready", http.StatusServiceUnavailable)

				return
			}
		}

		w.WriteHeader(http.StatusOK)
	})

	return mux
}

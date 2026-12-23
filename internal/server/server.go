// Package server serves the portal: the UI and the JSON API with their middleware, the OTLP
// intake of the journal and the probes and metrics, each on a listener of its own.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

const (
	maxBody         = 1 << 20
	requestDeadline = 30 * time.Second
	exportDeadline  = 15 * time.Minute
	shutdownTimeout = 20 * time.Second
	permissions     = "accelerometer=(), camera=(), display-capture=(), geolocation=(), gyroscope=(), hid=(), " +
		"magnetometer=(), microphone=(), midi=(), payment=(), serial=(), usb=()"
)

var exportPaths = []string{"/api/v1/focus", "/api/v1/me/export", "/api/v1/people/export"}

// Authenticator signs people in and out and puts the actor of a request into its context.
type Authenticator interface {
	Login(w http.ResponseWriter, r *http.Request)
	Callback(w http.ResponseWriter, r *http.Request)
	Logout(w http.ResponseWriter, r *http.Request)
	Middleware(next http.Handler) http.Handler
}

// Options configure the UI and API handler.
type Options struct {
	// PublicURL is the portal's origin; writes must come from it.
	PublicURL *url.URL
	// FormOrigin is an origin besides the portal's to which forms may submit or redirect, the
	// provider's end-session endpoint; empty for none.
	FormOrigin string
	// HSTSMaxAge sets Strict-Transport-Security when positive.
	HSTSMaxAge time.Duration
	// Currency is the ISO 4217 code of every amount, which GET /api/v1/me reports.
	Currency string
	Log      *slog.Logger
	Metrics  *Metrics
}

// Handler returns the handler of the UI and API listener. register adds the API routes under
// /api/v1 to the mux it is given; GET /api/v1/me is added here. The access table decides who may
// call a route before its handler runs: 401 without an actor, 403 for an actor the table does not
// admit, and a route the table does not name (see ListedRoutes) is for admins only.
func Handler(o Options, auth Authenticator, register func(*http.ServeMux), spa http.Handler) http.Handler {
	api := http.NewServeMux()
	register(api)
	api.HandleFunc("GET /api/v1/me", me(o.Currency))
	api.HandleFunc(unknownRoute, func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "No such route.")
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/login", auth.Login)
	mux.HandleFunc("GET /auth/callback", auth.Callback)
	mux.HandleFunc("POST /auth/logout", auth.Logout)
	mux.Handle("/auth/", http.NotFoundHandler())
	mux.Handle("/api/", auth.Middleware(named(access(api))))
	mux.Handle("/", spa)

	return recoverer(o.Log, securityHeaders(o, limits(sameOrigin(o.PublicURL.String(), o.Metrics.instrument(mux)))))
}

func me(currency string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, _ := identity.ActorFrom(r.Context())
		writeJSON(w, http.StatusOK, struct {
			Name     string           `json:"name"`
			Admin    bool             `json:"admin"`
			Roles    []string         `json:"roles"`
			Contact  identity.Contact `json:"contact"`
			Currency string           `json:"currency"`
		}{a.Name, a.Admin, a.RoleNames(), a.Contact(), currency})
	}
}

func securityHeaders(o Options, next http.Handler) http.Handler {
	formAction := "'self'"
	if o.FormOrigin != "" {
		formAction += " " + o.FormOrigin
	}

	csp := "default-src 'self'; form-action " + formAction + "; frame-ancestors 'none'; base-uri 'none'"

	hsts := ""
	if o.HSTSMaxAge > 0 {
		hsts = "max-age=" + strconv.FormatInt(int64(o.HSTSMaxAge/time.Second), 10)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", permissions)

		if hsts != "" {
			h.Set("Strict-Transport-Security", hsts)
		}

		next.ServeHTTP(w, r)
	})
}

func limits(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)

		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)

			return
		}

		deadline := requestDeadline
		if slices.Contains(exportPaths, r.URL.Path) {
			deadline = exportDeadline
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(exportDeadline))
		}

		ctx, cancel := context.WithTimeout(r.Context(), deadline)
		defer cancel()

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func safe(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

func sameOrigin(origin string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !safe(r.Method) && r.Header.Get("Origin") != origin {
			writeError(w, http.StatusForbidden, "cross_origin", "Writes are accepted from the portal's own pages only.")

			return
		}

		next.ServeHTTP(w, r)
	})
}

func recoverer(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &recorder{ResponseWriter: w}

		defer func(ctx context.Context) {
			v := recover()
			if v == nil {
				return
			}

			if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(v)
			}

			log.ErrorContext(ctx, "handler panicked", "method", r.Method, "path", r.URL.Path,
				"panic", fmt.Sprint(v), "stack", string(debug.Stack()))

			if !rec.wrote {
				writeError(rec, http.StatusInternalServerError, "internal", "Internal error.")
			}
		}(r.Context())

		next.ServeHTTP(rec, r)
	})
}

type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	var b errorBody

	b.Error.Code, b.Error.Message = code, message

	writeJSON(w, status, b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type recorder struct {
	http.ResponseWriter

	status int
	wrote  bool
}

func (r *recorder) WriteHeader(status int) {
	if !r.wrote {
		r.status, r.wrote = status, true
	}

	r.ResponseWriter.WriteHeader(status)
}

func (r *recorder) Write(b []byte) (int, error) {
	if !r.wrote {
		r.status, r.wrote = http.StatusOK, true
	}

	return r.ResponseWriter.Write(b)
}

func (r *recorder) Flush() {
	if !r.wrote {
		r.status, r.wrote = http.StatusOK, true
	}

	_ = http.NewResponseController(r.ResponseWriter).Flush()
}

func (r *recorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// Serve runs every server until ctx ends, then stops them from accepting, waits up to 20 seconds
// for the requests in flight and returns. It returns early with the error of a server that
// fails.
func Serve(ctx context.Context, log *slog.Logger, servers ...*http.Server) error {
	errs := make(chan error, len(servers))

	for _, s := range servers {
		go func() {
			log.InfoContext(ctx, "listening", "addr", s.Addr)

			if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				errs <- fmt.Errorf("serve %s: %w", s.Addr, err)

				return
			}

			errs <- nil
		}()
	}

	var first error

	received := 0

	select {
	case first = <-errs:
		received = 1
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()

	var all []error

	for _, s := range servers {
		if err := s.Shutdown(shutdownCtx); err != nil {
			all = append(all, fmt.Errorf("shutdown %s: %w", s.Addr, err))
		}
	}

	for range len(servers) - received {
		if err := <-errs; err != nil {
			all = append(all, err)
		}
	}

	return errors.Join(append([]error{first}, all...)...)
}

// New returns a server on addr with the timeouts of the portal and its errors logged to log.
func New(addr string, h http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       time.Minute,
		WriteTimeout:      time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}
}

// OTLP returns the handler of the OTLP listener: POST /v1/logs to ingest, with panics answered
// as 500 and logged.
func OTLP(ingest http.Handler, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("POST /v1/logs", ingest)

	return recoverer(log, mux)
}

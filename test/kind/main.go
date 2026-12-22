// Command fixtures serves what the kind end-to-end test (hack/test-kind.ts) needs besides the
// portal and the gateway: the OpenID provider of internal/oidctest under a fixed issuer URL, an
// endpoint that signs a person's access token with the claims a test names, and an
// OpenAI-compatible upstream whose chat completions answer with fixed usage and never call a model.
// It is not part of the portal's image.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/oidctest"
)

const (
	promptTokens     = 1000
	cachedTokens     = 300
	cacheWriteTokens = 200
	completionTokens = 100
)

func main() {
	os.Exit(start())
}

func start() int {
	issuerAddr := flag.String("issuer-addr", ":8080", "listen address of the OpenID provider")
	issuerURL := flag.String("issuer-url", "", "the issuer URL clients reach the provider at")
	redirectURIs := flag.String("redirect-uris", "", "comma-separated redirect URIs the provider sends the browser back to after sign-in")
	postLogoutURIs := flag.String("post-logout-redirect-uris", "", "comma-separated URIs the provider sends the browser back to after sign-out")
	upstreamAddr := flag.String("upstream-addr", ":8081", "listen address of the model upstream")
	mintAddr := flag.String("mint-addr", ":8082", "listen address of the endpoint that signs access tokens")

	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))

	if *issuerURL == "" {
		log.Error("-issuer-url is required")

		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client := oidctest.Client{RedirectURIs: list(*redirectURIs), PostLogoutRedirectURIs: list(*postLogoutURIs)}

	if err := run(ctx, log, addrs{issuer: *issuerAddr, upstream: *upstreamAddr, mint: *mintAddr}, *issuerURL, client); err != nil {
		log.Error("fixtures", "error", err)

		return 1
	}

	return 0
}

func list(s string) []string {
	if s == "" {
		return nil
	}

	return strings.Split(s, ",")
}

type addrs struct {
	issuer, upstream, mint string
}

func run(ctx context.Context, log *slog.Logger, a addrs, issuerURL string, client oidctest.Client) error {
	lc := net.ListenConfig{}

	issuerListener, err := lc.Listen(ctx, "tcp", a.issuer)
	if err != nil {
		return err
	}

	issuer := oidctest.StartAt(issuerListener, issuerURL, client)
	defer issuer.Close()

	upstream := &http.Server{Addr: a.upstream, Handler: upstreamHandler(log), ReadHeaderTimeout: 5 * time.Second}
	mint := &http.Server{Addr: a.mint, Handler: mintHandler(issuer, issuerURL), ReadHeaderTimeout: 5 * time.Second}

	errs := make(chan error, 2)

	go func() { errs <- upstream.ListenAndServe() }()
	go func() { errs <- mint.ListenAndServe() }()

	log.Info("serving", "issuer", issuerURL, "redirect_uris", client.RedirectURIs, "post_logout_redirect_uris", client.PostLogoutRedirectURIs, "upstream", a.upstream, "mint", a.mint)

	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
	}

	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	if err := errors.Join(upstream.Shutdown(shutdown), mint.Shutdown(shutdown)); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	return nil
}

type mintRequest struct {
	Subject    string   `json:"sub"`
	ObjectID   string   `json:"oid"`
	Name       string   `json:"name"`
	Groups     []string `json:"groups"`
	CostCenter string   `json:"cost_center"`
	Audience   string   `json:"audience"`
}

func mintHandler(issuer *oidctest.Issuer, issuerURL string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("POST /mint", func(w http.ResponseWriter, r *http.Request) {
		var req mintRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || req.Subject == "" || req.Audience == "" {
			http.Error(w, "a JSON body with sub and audience is required", http.StatusBadRequest)

			return
		}

		now := time.Now()
		claims := map[string]any{
			"iss": issuerURL, "aud": req.Audience, "sub": req.Subject, "iat": now.Unix(), "exp": now.Add(15 * time.Minute).Unix(),
			"preferred_username": req.Name, "groups": req.Groups,
		}

		if req.CostCenter != "" {
			claims["cost_center"] = req.CostCenter
		}

		if req.ObjectID != "" {
			claims["oid"] = req.ObjectID
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": issuer.Sign(claims)})
	})

	return mux
}

type chatRequest struct {
	Model string `json:"model"`
}

func upstreamHandler(log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)

			return
		}

		var req chatRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil || req.Model == "" {
			http.Error(w, `{"error":{"message":"a JSON body with model is required"}}`, http.StatusBadRequest)

			return
		}

		log.Info("chat completion", "model", req.Model, "path", r.URL.Path)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(completion(req.Model))
	})

	return mux
}

func completion(model string) map[string]any {
	return map[string]any{
		"id":      "chatcmpl-kind-e2e",
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   model,
		"choices": []map[string]any{{
			"index":         0,
			"message":       map[string]string{"role": "assistant", "content": "stub answer"},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{
			"prompt_tokens":     promptTokens,
			"completion_tokens": completionTokens,
			"total_tokens":      promptTokens + completionTokens,
			"prompt_tokens_details": map[string]int{
				"cached_tokens":      cachedTokens,
				"cache_write_tokens": cacheWriteTokens,
			},
			"completion_tokens_details": map[string]int{"reasoning_tokens": 0},
		},
	}
}

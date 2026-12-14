// Command fixtures serves what the kind end-to-end test (hack/test-kind.ts) needs besides the
// portal and the gateway: the OpenID provider of internal/oidctest under a fixed issuer URL, and an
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

	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))

	if *issuerURL == "" {
		log.Error("-issuer-url is required")

		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client := oidctest.Client{RedirectURIs: list(*redirectURIs), PostLogoutRedirectURIs: list(*postLogoutURIs)}

	if err := run(ctx, log, *issuerAddr, *issuerURL, client, *upstreamAddr); err != nil {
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

func run(ctx context.Context, log *slog.Logger, issuerAddr, issuerURL string, client oidctest.Client, upstreamAddr string) error {
	lc := net.ListenConfig{}

	issuerListener, err := lc.Listen(ctx, "tcp", issuerAddr)
	if err != nil {
		return err
	}

	issuer := oidctest.StartAt(issuerListener, issuerURL, client)
	defer issuer.Close()

	upstream := &http.Server{Addr: upstreamAddr, Handler: upstreamHandler(log), ReadHeaderTimeout: 5 * time.Second}

	errs := make(chan error, 1)

	go func() { errs <- upstream.ListenAndServe() }()

	log.Info("serving", "issuer", issuerURL, "redirect_uris", client.RedirectURIs, "post_logout_redirect_uris", client.PostLogoutRedirectURIs, "upstream", upstreamAddr)

	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
	}

	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	if err := upstream.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	return nil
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

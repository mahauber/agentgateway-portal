// Package focusexport runs the two scripts of focus-export/, the files the CronJob mounts, against a
// provider and a portal of its own, and checks the CronJob's images and the Prometheus rules.
package focusexport

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

const (
	exportDir = "../../focus-export"
	clientID  = "focus-export"
	created   = "2026-12-22T03:00:41Z"
	parquet   = "application/vnd.apache.parquet"
)

func secretValue() string { return `pa"ss\wo+rd %41&=` }

func tokenValue() string { return strings.Join([]string{"header", "payload", "signature"}, ".") }

type portal struct {
	*httptest.Server

	token  http.HandlerFunc
	export http.HandlerFunc

	mu      sync.Mutex
	exports []string
	forms   []map[string][]string
	bearers []string
}

func body(r *http.Request) string {
	return "FOCUS " + r.URL.Query().Get("from") + "\n"
}

func start(t *testing.T) *portal {
	t.Helper()

	p := &portal{
		token: func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprintf(w, `{"token_type": "Bearer", "access_token" : %q, "expires_in":300}`, tokenValue())
		},
		export: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", parquet)
			_, _ = io.WriteString(w, body(r))
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()

		p.mu.Lock()
		p.forms = append(p.forms, r.PostForm)
		p.mu.Unlock()

		p.token(w, r)
	})
	mux.HandleFunc("GET /api/v1/focus", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()

		p.mu.Lock()
		p.exports = append(p.exports, q.Get("from")+" "+q.Get("to")+" "+q.Get("version")+" "+q.Get("format"))
		p.bearers = append(p.bearers, r.Header.Get("Authorization"))
		p.mu.Unlock()

		p.export(w, r)
	})

	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)

	return p
}

type result struct {
	work   string
	output string
	err    error
}

func executable(t *testing.T, dir, name, script string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, script, bin string, env ...string) (string, error) {
	t.Helper()

	path, err := filepath.Abs(filepath.Join(exportDir, script))
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(t.Context(), "sh", path)
	cmd.Env = slices.Concat([]string{"PATH=" + bin + ":" + os.Getenv("PATH")}, env)

	out, err := cmd.CombinedOutput()

	return string(out), err
}

func download(t *testing.T, p *portal, today string, env ...string) result {
	t.Helper()

	for _, tool := range []string{"curl", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " missing")
		}
	}

	bin, work := t.TempDir(), t.TempDir()
	executable(t, bin, "date", `case "$*" in *%H*) echo `+created+`;; *) echo `+today+`;; esac`)

	secret := filepath.Join(t.TempDir(), "client-secret")
	if err := os.WriteFile(secret, []byte(secretValue()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := run(t, "download.sh", bin, append([]string{
		"PORTAL=" + p.URL, "TOKEN_URL=" + p.URL + "/token", "CLIENT_ID=" + clientID, "CLIENT_SECRET_FILE=" + secret,
		"SCOPE=", "FOCUS_VERSION=1.5", "FORMAT=parquet", "MONTHS_BACK=1", "WORK_DIR=" + work,
	}, env...)...)

	if strings.Contains(out, secretValue()) || strings.Contains(out, tokenValue()) {
		t.Errorf("the output holds the client secret or the token: %s", out)
	}

	return result{work: work, output: out, err: err}
}

func files(t *testing.T, dir string) []string {
	t.Helper()

	var found []string

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			found = append(found, strings.TrimPrefix(path, dir+"/"))
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return found
}

func TestDownload_months(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, today, back string
		want              []string
	}{
		{"in a month", "2026-12-22", "1", []string{"2026-12-01 2026-12-31", "2026-11-01 2026-11-30"}},
		{"month with a leading zero", "2026-09-08", "1", []string{"2026-09-01 2026-09-30", "2026-08-01 2026-08-31"}},
		{"first day of a month", "2026-10-01", "1", []string{"2026-09-01 2026-09-30", "2026-08-01 2026-08-31"}},
		{"second day of a month", "2026-10-02", "1", []string{"2026-10-01 2026-10-31", "2026-09-01 2026-09-30"}},
		{"first of January", "2027-01-01", "1", []string{"2026-12-01 2026-12-31", "2026-11-01 2026-11-30"}},
		{"January", "2027-01-15", "1", []string{"2027-01-01 2027-01-31", "2026-12-01 2026-12-31"}},
		{"first of February", "2027-02-01", "1", []string{"2027-01-01 2027-01-31", "2026-12-01 2026-12-31"}},
		{"first of March", "2027-03-01", "1", []string{"2027-02-01 2027-02-28", "2027-01-01 2027-01-31"}},
		{"first of March in a leap year", "2028-03-01", "1", []string{"2028-02-01 2028-02-29", "2028-01-01 2028-01-31"}},
		{"century without a leap day", "2100-03-01", "0", []string{"2100-02-01 2100-02-28"}},
		{"century with a leap day", "2400-02-29", "0", []string{"2400-02-01 2400-02-29"}},
		{"14 months back", "2028-03-15", "14", []string{
			"2028-03-01 2028-03-31", "2028-02-01 2028-02-29", "2028-01-01 2028-01-31", "2027-12-01 2027-12-31",
			"2027-11-01 2027-11-30", "2027-10-01 2027-10-31", "2027-09-01 2027-09-30", "2027-08-01 2027-08-31",
			"2027-07-01 2027-07-31", "2027-06-01 2027-06-30", "2027-05-01 2027-05-31", "2027-04-01 2027-04-30",
			"2027-03-01 2027-03-31", "2027-02-01 2027-02-28", "2027-01-01 2027-01-31",
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p := start(t)

			r := download(t, p, tt.today, "MONTHS_BACK="+tt.back)
			if r.err != nil {
				t.Fatalf("%v\n%s", r.err, r.output)
			}

			var exports, want []string

			for _, m := range tt.want {
				exports = append(exports, m+" 1.5 parquet")
				dir := "billing_period=" + m[:len("2026-12")]
				want = append(want, dir+"/focus.parquet", dir+"/manifest.json")
			}

			slices.Sort(want)

			if !slices.Equal(p.exports, exports) {
				t.Errorf("exports = %q, want %q", p.exports, exports)
			}

			if got := files(t, r.work); !slices.Equal(got, want) {
				t.Errorf("files = %q, want %q", got, want)
			}
		})
	}
}

func TestDownload_requests(t *testing.T) {
	t.Parallel()

	p := start(t)
	p.export = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		_, _ = io.WriteString(w, body(r))
	}

	r := download(t, p, "2026-12-22", "FORMAT=csv", "FOCUS_VERSION=1.4", "SCOPE=api://portal/.default", "MONTHS_BACK=0")
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.output)
	}

	form := map[string][]string{
		"grant_type": {"client_credentials"}, "client_id": {clientID}, "client_secret": {secretValue()}, "scope": {"api://portal/.default"},
	}
	if len(p.forms) != 1 || fmt.Sprint(p.forms[0]) != fmt.Sprint(form) {
		t.Errorf("token requests = %v, want one with %v", p.forms, form)
	}

	if !slices.Equal(p.exports, []string{"2026-12-01 2026-12-31 1.4 csv"}) || !slices.Equal(p.bearers, []string{"Bearer " + tokenValue()}) {
		t.Errorf("exports = %q with %d bearers, want December as CSV of FOCUS 1.4 with the token", p.exports, len(p.bearers))
	}

	raw, err := os.ReadFile(filepath.Join(r.work, "billing_period=2026-12", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}

	var manifest map[string]any
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}

	content := "FOCUS 2026-12-01\n"
	sum := sha256.Sum256([]byte(content))

	want := map[string]any{
		"file": "focus.csv", "focus_version": "1.4", "bytes": float64(len(content)), "sha256": hex.EncodeToString(sum[:]), "created": created,
	}
	if fmt.Sprint(manifest) != fmt.Sprint(want) {
		t.Errorf("manifest = %v, want %v", manifest, want)
	}
}

func TestDownload_retriesBusy(t *testing.T) {
	t.Parallel()

	p := start(t)
	answer := p.export
	refused := false
	p.export = func(w http.ResponseWriter, r *http.Request) {
		if !refused {
			refused = true

			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":"busy","message":"Other exports are running."}}`)

			return
		}

		answer(w, r)
	}

	r := download(t, p, "2026-12-22", "MONTHS_BACK=0")
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.output)
	}

	got, err := os.ReadFile(filepath.Join(r.work, "billing_period=2026-12", "focus.parquet"))
	if err != nil || string(got) != "FOCUS 2026-12-01\n" || len(p.exports) != 2 {
		t.Errorf("file = %q (%v) after %d requests, want the export after 2", got, err, len(p.exports))
	}
}

func status(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
}

func TestDownload_failures(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name    string
		change  func(p *portal)
		env     []string
		exports int
	}{
		{name: "token refused", change: func(p *portal) { p.token = status(http.StatusUnauthorized) }},
		{name: "answer without a token", change: func(p *portal) {
			p.token = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"error":"invalid_scope"}`) }
		}},
		{name: "token endpoint redirects", change: func(p *portal) {
			p.token = func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/login", http.StatusFound) }
		}},
		{name: "no client secret", env: []string{"CLIENT_SECRET_FILE=/does/not/exist"}},
		{name: "months back not a number", env: []string{"MONTHS_BACK=-1"}},
		{name: "months back empty", env: []string{"MONTHS_BACK="}},
		{name: "without the role", change: func(p *portal) { p.export = status(http.StatusForbidden) }, exports: 1},
		{name: "portal redirects", change: func(p *portal) {
			p.export = func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/login", http.StatusFound) }
		}, exports: 1},
		{name: "a page instead of a file", change: func(p *portal) {
			p.export = func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				_, _ = io.WriteString(w, "<html>Sign in</html>")
			}
		}, exports: 1},
		{name: "download cut short", change: func(p *portal) {
			p.export = func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", parquet)
				_, _ = io.WriteString(w, "PAR1")
				_ = http.NewResponseController(w).Flush()

				panic(http.ErrAbortHandler)
			}
		}, exports: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p := start(t)
			if tt.change != nil {
				tt.change(p)
			}

			r := download(t, p, "2026-12-22", tt.env...)
			if r.err == nil {
				t.Errorf("the script succeeded: %s", r.output)
			}

			if r.output == "" {
				t.Error("the script failed without a word")
			}

			if len(p.exports) != tt.exports {
				t.Errorf("%d exports requested, want %d", len(p.exports), tt.exports)
			}

			for _, f := range files(t, r.work) {
				if filepath.Base(f) == "manifest.json" {
					t.Errorf("%s written after a failure", f)
				}
			}
		})
	}
}

func TestUpload(t *testing.T) {
	t.Parallel()

	const (
		data     = "copy /work store:bucket/prefix --verbose --ignore-times --exclude manifest.json"
		manifest = "copy /work store:bucket/prefix --verbose --ignore-times --include manifest.json"
	)

	for _, tt := range []struct {
		name, fail string
		ok         bool
		want       []string
	}{
		{name: "manifests last", ok: true, want: []string{data, manifest}},
		{name: "no manifest after failed files", fail: "--exclude", want: []string{data}},
		{name: "failed manifests fail the job", fail: "--include", want: []string{data, manifest}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			bin := t.TempDir()
			executable(t, bin, "rclone", `echo "$*"; case "$*" in *"${FAIL:-none}"*) exit 1;; esac`)

			out, err := run(t, "upload.sh", bin, "WORK_DIR=/work", "DEST=store:bucket/prefix", "FAIL="+tt.fail)
			if (err == nil) != tt.ok {
				t.Errorf("error = %v, want success %v", err, tt.ok)
			}

			if got := strings.Split(strings.TrimSpace(out), "\n"); !slices.Equal(got, tt.want) {
				t.Errorf("rclone calls = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCronJob_images(t *testing.T) {
	t.Parallel()

	manifest, err := os.ReadFile(filepath.Join(exportDir, "cronjob.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	for _, stage := range []string{"curl", "rclone"} {
		var stderr bytes.Buffer

		cmd := exec.CommandContext(t.Context(), "../../hack/versions.sh", "refs", stage)
		cmd.Stderr = &stderr

		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%v: %s", err, stderr.String())
		}

		if want := "image: docker.io/" + strings.TrimSpace(string(out)) + "\n"; !strings.Contains(string(manifest), want) {
			t.Errorf("focus-export/cronjob.yaml does not name the image of test/versions: %s", want)
		}
	}
}

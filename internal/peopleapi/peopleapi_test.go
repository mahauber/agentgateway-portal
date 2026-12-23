package peopleapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/people"
)

type fakePeople struct {
	People

	preview  people.Preview
	erasure  people.Erasure
	actions  people.Actions
	found    people.Found
	err      error
	late     error
	searched string
	person   people.Person
	by       identity.Actor
	reason   string
	gzip     bool
	exports  int
}

func (f *fakePeople) Search(_ context.Context, text string) (people.Found, error) {
	f.searched = text

	return f.found, f.err
}

func (f *fakePeople) Export(_ context.Context, p people.Person, compressed bool, begin func() io.Writer) error {
	f.person, f.gzip = p, compressed
	f.exports++

	if f.err != nil {
		return f.err
	}

	_, err := io.WriteString(begin(), `{"format":1}`)

	return errors.Join(err, f.late)
}

func (f *fakePeople) ExportFor(ctx context.Context, p people.Person, by identity.Actor, reason string, compressed bool, begin func(int64) io.Writer) error {
	f.by, f.reason = by, reason

	return f.Export(ctx, p, compressed, func() io.Writer { return begin(7) })
}

var (
	employee = identity.Actor{
		Name: "employee1", Subject: "sub-1", Issuer: "https://id.example", Email: "employee1@example.org", Person: "oid-1", Groups: []string{"team"},
	}
	admin = identity.Actor{Name: "admin1", Subject: "sub-admin1", Issuer: "https://id.example", Admin: true}
)

func send(t *testing.T, f *fakePeople, actor *identity.Actor, method, target, body string, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()

	api := New(f, slog.New(slog.DiscardHandler))
	api.now = func() time.Time { return time.Date(2026, 12, 23, 23, 30, 0, 0, time.FixedZone("", -3600)) }

	mux := http.NewServeMux()
	api.Register(mux)

	r := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	r.Header.Set(CSRFHeader, "1")

	for k, v := range header {
		r.Header.Set(k, v)
	}

	if actor != nil {
		r = r.WithContext(identity.WithActor(r.Context(), *actor))
	}

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)

	return w
}

func TestMine_takesThePersonFromTheActorOnly(t *testing.T) {
	t.Parallel()

	f := &fakePeople{}
	w := send(t, f, &employee, http.MethodGet,
		"/api/v1/me/export?journal_ids=oid-2&subject=sub-2&email=other@example.org&person=oid-2&user=sub-2",
		`{"journal_ids":["oid-2"],"sign_ins":[{"subject":"sub-2","issuer":"https://id.example"}],"emails":["other@example.org"]}`,
		map[string]string{"X-Person": "oid-2", "X-Forwarded-User": "sub-2", "X-Forwarded-Email": "other@example.org"})

	if w.Code != http.StatusOK || w.Body.String() != `{"format":1}` {
		t.Fatalf("own export = %d %s", w.Code, w.Body.String())
	}

	if !reflect.DeepEqual(f.person, people.Of(employee)) {
		t.Errorf("exported %+v, want the ids of the sign-in", f.person)
	}

	for name, expected := range map[string]string{
		"Content-Type": "application/json", "Content-Disposition": `attachment; filename="my-data-2026-12-24.json"`, "Cache-Control": "no-store",
	} {
		if got := w.Header().Get(name); got != expected {
			t.Errorf("%s = %q, want %q", name, got, expected)
		}
	}

	for name, a := range map[string]*identity.Actor{"nobody": nil, "without a name": {Subject: "x"}, "without a subject": {Name: "x"}} {
		if w := send(t, f, a, http.MethodGet, "/api/v1/me/export", "", nil); w.Code != http.StatusUnauthorized {
			t.Errorf("own export of an actor %s = %d", name, w.Code)
		}
	}
}

func TestExport_answers(t *testing.T) {
	t.Parallel()

	const valid = `{"journal_ids":["oid-2"],"sign_ins":[{"subject":"sub-2","issuer":"https://id.example"}],"emails":["e@example.org"],"names":["Two, E"],"reason":"Case 2026-114"}`

	f := &fakePeople{}
	if w := send(t, f, &admin, http.MethodPost, "/api/v1/people/export", valid, nil); w.Code != http.StatusOK ||
		w.Header().Get("Content-Disposition") != `attachment; filename="person-export-7.json"` {
		t.Fatalf("export = %d %v %s", w.Code, w.Header(), w.Body.String())
	}

	expected := people.Person{
		JournalIDs: []string{"oid-2"}, SignIns: []people.SignIn{{Subject: "sub-2", Issuer: "https://id.example"}}, Emails: []string{"e@example.org"},
		Names: []string{"Two, E"},
	}
	if !reflect.DeepEqual(f.person, expected) || f.by.Subject != admin.Subject || f.reason != "Case 2026-114" {
		t.Errorf("exported %+v by %+v for %q", f.person, f.by, f.reason)
	}

	f.exports = 0

	for name, body := range map[string]string{
		"nobody":            `{"reason":"r"}`,
		"no reason":         `{"journal_ids":["a"]}`,
		"a blank reason":    `{"journal_ids":["a"],"reason":"  "}`,
		"a long reason":     `{"journal_ids":["a"],"reason":"` + strings.Repeat("a", 501) + `"}`,
		"a control in it":   `{"journal_ids":["a"],"reason":"a\nb"}`,
		"a half sign-in":    `{"sign_ins":[{"subject":"s"}],"reason":"r"}`,
		"an unknown member": `{"journal_ids":["a"],"reason":"r","preview":true}`,
		"a NUL in an id":    `{"journal_ids":["a\u0000"],"reason":"r"}`,
		"no JSON":           `x`,
		"two values":        valid + valid,
		"too large":         `{"journal_ids":["` + strings.Repeat("a", maxBody) + `"],"reason":"r"}`,
	} {
		if w := send(t, f, &admin, http.MethodPost, "/api/v1/people/export", body, nil); w.Code != http.StatusBadRequest || f.exports != 0 {
			t.Errorf("export with %s = %d, %d exports; want 400 and none", name, w.Code, f.exports)
		}
	}
}

func TestExport_failures(t *testing.T) {
	t.Parallel()

	for _, route := range []struct {
		actor                *identity.Actor
		method, target, body string
	}{
		{&employee, http.MethodGet, "/api/v1/me/export", ""},
		{&admin, http.MethodPost, "/api/v1/people/export", `{"journal_ids":["a"],"reason":"r"}`},
		{&admin, http.MethodPost, "/api/v1/people/search", `{"text":"anna"}`},
	} {
		for _, tt := range []struct {
			err    error
			status int
			text   string
		}{
			{people.ErrBusy, http.StatusTooManyRequests, `"busy"`},
			{fmt.Errorf("write: %w", people.ErrTooLarge), http.StatusInsufficientStorage, `"too_large"`},
			{&people.UnavailableError{Gateway: "remote", Err: errors.New("dial 10.0.0.1")}, http.StatusServiceUnavailable, "The gateway remote cannot be read right now"},
			{errors.Join(people.ErrDatabase, errors.New("at 10.0.0.1")), http.StatusNotImplemented, "PostgreSQL 17 or later and a database with the encoding UTF8"},
			{&people.InvalidError{Err: people.ErrReasonNames}, http.StatusBadRequest, "Name your case instead"},
			{errors.New("dial 10.0.0.1"), http.StatusServiceUnavailable, "cannot be read completely"},
		} {
			if strings.HasSuffix(route.target, "search") && (errors.Is(tt.err, people.ErrBusy) || errors.Is(tt.err, people.ErrTooLarge)) {
				continue
			}

			w := send(t, &fakePeople{err: tt.err}, route.actor, route.method, route.target, route.body, nil)
			if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.text) || strings.Contains(w.Body.String(), "10.0.0.1") {
				t.Errorf("%s with %v = %d %s", route.target, tt.err, w.Code, w.Body.String())
			}

			if (w.Header().Get("Retry-After") == "60") != (tt.status == http.StatusTooManyRequests) || w.Header().Get("Content-Disposition") != "" {
				t.Errorf("%s with %v answers the headers %v", route.target, tt.err, w.Header())
			}
		}
	}
}

func TestExport_encoding(t *testing.T) {
	t.Parallel()

	for accepted, expected := range map[string]bool{
		"": false, "gzip": true, "br, GZIP ;q=0.5": true, "gzip;q=0": false, "gzip; q=0.0, br": false, "gzip;q=x": false, "x-gzip-not, identity": false,
	} {
		f := &fakePeople{}
		header := map[string]string{"Accept-Encoding": accepted}

		for _, w := range []*httptest.ResponseRecorder{
			send(t, f, &employee, http.MethodGet, "/api/v1/me/export", "", header),
			send(t, f, &admin, http.MethodPost, "/api/v1/people/export", `{"journal_ids":["a"],"reason":"r"}`, header),
		} {
			if got := w.Header().Get("Content-Encoding"); f.gzip != expected || (got == "gzip") != expected || w.Header().Get("Vary") != "Accept-Encoding" {
				t.Errorf("Accept-Encoding %q: compressed %t, headers %v", accepted, f.gzip, w.Header())
			}
		}
	}
}

type endless struct {
	people.Service

	ended chan error
}

func (e *endless) Export(_ context.Context, _ people.Person, _ bool, begin func() io.Writer) error {
	w, chunk := begin(), make([]byte, 32<<10)

	for {
		if _, err := w.Write(chunk); err != nil {
			e.ended <- err

			return err
		}
	}
}

func TestExport_stalledClient(t *testing.T) {
	t.Parallel()

	for name, within := range map[string]time.Duration{"stalled": 0, "at the end of its time": 300 * time.Millisecond} {
		e := &endless{ended: make(chan error, 1)}
		api := New(e, slog.New(slog.DiscardHandler))
		api.stall = 300 * time.Millisecond

		if within > 0 {
			api.stall = time.Hour
		}

		mux := http.NewServeMux()
		api.Register(mux)

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := identity.WithActor(r.Context(), employee)

			if within > 0 {
				limited, cancel := context.WithTimeout(ctx, within)
				defer cancel()

				ctx = limited
			}

			mux.ServeHTTP(w, r.WithContext(ctx))
		}))

		r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/api/v1/me/export", nil)
		if err != nil {
			t.Fatal(err)
		}

		res, err := server.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}

		select {
		case err := <-e.ended:
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("%s: the send ended with %v, want a timeout", name, err)
			}
		case <-time.After(20 * time.Second):
			t.Errorf("%s: the send goes on although the client reads nothing", name)
		}

		_ = res.Body.Close()

		server.CloseClientConnections()
		server.Close()
	}
}

func TestExport_cutShort(t *testing.T) {
	t.Parallel()

	for target, actor := range map[string]*identity.Actor{"/api/v1/me/export": &employee, "/api/v1/people/export": &admin} {
		func() {
			defer func() {
				if v := recover(); v != http.ErrAbortHandler { //nolint:errorlint,err113 // the server compares the panic value itself
					t.Errorf("%s failing midway = %v, want the connection aborted", target, v)
				}
			}()

			method, body := http.MethodGet, ""
			if actor.Admin {
				method, body = http.MethodPost, `{"journal_ids":["a"],"reason":"r"}`
			}

			send(t, &fakePeople{late: errors.New("the database went away")}, actor, method, target, body, nil)
		}()
	}
}

func TestSearch_answers(t *testing.T) {
	t.Parallel()

	f := &fakePeople{found: people.Found{SignIns: []people.FoundSignIn{{
		Subject: "s", Issuer: "i", Name: "Anna", Email: "anna@example.org", JournalID: "j",
	}}}}

	w := send(t, f, &admin, http.MethodPost, "/api/v1/people/search", `{"text":"anna"}`, nil)
	if expected := `{"journal_ids":[],"sign_ins":[{"subject":"s","issuer":"i","name":"Anna","email":"anna@example.org","journal_id":"j"}],"owners":[],"truncated":false}`; w.Code != http.StatusOK ||
		f.searched != "anna" || w.Body.String() != expected || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("search = %d %s", w.Code, w.Body.String())
	}

	if w := send(t, &fakePeople{err: people.ErrText}, &admin, http.MethodPost, "/api/v1/people/search", `{"text":"a"}`, nil); w.Code != http.StatusBadRequest {
		t.Errorf("search for a short text = %d", w.Code)
	}
}

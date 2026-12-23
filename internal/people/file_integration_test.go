//go:build integration

package people

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

type stopped struct{ reached, leave chan struct{} }

func (w stopped) Write(b []byte) (int, error) {
	select {
	case <-w.leave:
	default:
		close(w.reached)
		<-w.leave
	}

	return len(b), nil
}

func manyCalls(t *testing.T, s *Service, n int) {
	t.Helper()

	if _, err := s.pool.Exec(t.Context(), `INSERT INTO journal_event (occurred_at, request_id, caller_kind, caller_id, caller_name, cost_center,
			model, real_model, client, input_tokens, output_tokens, cost_eur, http_status)
		SELECT date_trunc('month', now()) + n * interval '1 second', md5(n::text), 'person', $1, $2, 'cc', 'high', 'real', 'cli', n, n % 700,
			n * 0.0000123, 200 FROM generate_series(1, $3::int) n`, anna.journalID(), anna.name, n); err != nil {
		t.Fatal(err)
	}
}

func TestExport_slowClient(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	s := New(pool, []Gateway{{Name: "default", Keys: keyService(t, newClient(t))}}, nil, "EUR", slog.New(slog.DiscardHandler))
	manyCalls(t, s, 20_000)

	for name, export := range map[string]func(io.Writer) error{
		"own": func(w io.Writer) error {
			return s.Export(t.Context(), Of(anna.actor()), false, func() io.Writer { return w })
		},
		"admin": func(w io.Writer) error {
			return s.ExportFor(t.Context(), anna.confirmed(), bob.actor(), "r", false, func(int64) io.Writer { return w })
		},
	} {
		slow := stopped{reached: make(chan struct{}), leave: make(chan struct{})}
		done := make(chan error, 1)

		go func() { done <- export(slow) }()

		<-slow.reached

		if n := pool.Stat().AcquiredConns(); n != 0 {
			t.Errorf("%s: %d connections are held while the client reads", name, n)
		}

		if err := export(io.Discard); err != nil {
			t.Errorf("%s: another export beside the slow client = %v", name, err)
		}

		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		store := journal.New(pool, journal.Retention{EventMonths: 1, DailyMonths: 13})

		if _, err := store.Maintain(ctx, time.Now().AddDate(0, 2, 0)); err != nil {
			t.Errorf("%s: Maintain beside the slow client = %v", name, err)
		}

		if _, err := store.Maintain(ctx, time.Now()); err != nil {
			t.Errorf("%s: Maintain beside the slow client = %v", name, err)
		}

		if _, err := store.Write(ctx, []journal.Entry{{
			OccurredAt: time.Now(), RequestID: name, CallerKind: usage.Person, CallerID: "x", Model: "m", CostEUR: "0",
		}}); err != nil {
			t.Errorf("%s: a journal write beside the slow client = %v", name, err)
		}

		cancel()
		close(slow.leave)

		if err := <-done; err != nil {
			t.Errorf("%s: the slow export = %v", name, err)
		}
	}
}

func TestExport_tooLarge(t *testing.T) {
	t.Parallel()

	s := New(freshPool(t), nil, nil, "EUR", slog.New(slog.DiscardHandler))
	manyCalls(t, s, 5_000)

	s.maxFile = 64 << 10

	if err := s.Export(t.Context(), Of(anna.actor()), true, neverBegins(t)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Export() = %v, want ErrTooLarge", err)
	}

	if err := s.ExportFor(t.Context(), anna.confirmed(), bob.actor(), "r", true, func(int64) io.Writer { return neverBegins(t)() }); !errors.Is(err, ErrTooLarge) {
		t.Errorf("ExportFor() = %v, want ErrTooLarge", err)
	}

	if list := recorded(t, s); len(list) != 0 {
		t.Errorf("an export that never began was recorded: %+v", list)
	}

	if err := s.Export(t.Context(), Of(bob.actor()), true, func() io.Writer { return io.Discard }); err != nil {
		t.Errorf("an export after one that was too large = %v", err)
	}
}

func TestExport_waitingFiles(t *testing.T) {
	t.Parallel()

	s := New(freshPool(t), nil, nil, "EUR", slog.New(slog.DiscardHandler))
	s.maxFile = chunkBytes

	done := make(chan error, waitingFiles)
	slow := make([]stopped, waitingFiles)

	for i := range slow {
		slow[i] = stopped{reached: make(chan struct{}), leave: make(chan struct{})}

		go func() { done <- s.Export(t.Context(), Of(anna.actor()), true, func() io.Writer { return slow[i] }) }()

		<-slow[i].reached
	}

	if err := s.Export(t.Context(), Of(bob.actor()), true, neverBegins(t)); !errors.Is(err, ErrBusy) {
		t.Errorf("an export while the memory is full = %v, want ErrBusy", err)
	}

	if err := s.ExportFor(t.Context(), bob.confirmed(), anna.actor(), "r", true, func(int64) io.Writer { return io.Discard }); err != nil {
		t.Errorf("an admin's export while people read slowly = %v", err)
	}

	for i := range slow {
		close(slow[i].leave)

		if err := <-done; err != nil {
			t.Error(err)
		}
	}

	if err := s.Export(t.Context(), Of(bob.actor()), true, func() io.Writer { return io.Discard }); err != nil {
		t.Errorf("an export after the memory was freed = %v", err)
	}
}

func TestExport_compressed(t *testing.T) {
	t.Parallel()

	s := New(freshPool(t), nil, nil, "EUR", slog.New(slog.DiscardHandler))
	s.now = func() time.Time { return time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC) }

	manyCalls(t, s, 5_000)

	var packed bytes.Buffer
	if err := s.Export(t.Context(), Of(anna.actor()), true, func() io.Writer { return &packed }); err != nil {
		t.Fatal(err)
	}

	z, err := gzip.NewReader(&packed)
	if err != nil {
		t.Fatal(err)
	}

	text, err := io.ReadAll(z)
	if plain := exportOf(t, s, Of(anna.actor())); err != nil || string(text) != plain {
		t.Errorf("the compressed document of %d bytes is not the plain one of %d, %v", len(text), len(plain), err)
	}
}

func TestExport_addressOfAnotherSession(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	service := keyService(t, newClient(t))
	owner := identity.Contact{Kind: identity.ContactPerson, Email: anna.email()}
	_, _, err := service.Create(t.Context(), bob.actor(), keys.CreateInput{Name: "former", Settings: settings(owner, "p")})

	if err = errors.Join(err, service.Revoke(t.Context(), bob.actor(), "former", keys.RevokeInput{Reason: "left", ConfirmName: "former"})); err != nil {
		t.Fatal(err)
	}

	s := New(pool, []Gateway{{Name: "default", Keys: service}}, nil, "EUR", slog.New(slog.DiscardHandler))

	if export := exportOf(t, s, Of(anna.actor())); !strings.Contains(export, `"former"`) {
		t.Errorf("a key of the address is missing while nobody else has it: %s", export)
	}

	if _, err := pool.Exec(t.Context(), `INSERT INTO auth_session (token_hash, subject, issuer, name, admin, id_token, expires_at, email)
		VALUES (sha256('x'), 'predecessor', $1, 'Dora', false, 'x', now(), 'Anna@Example.org')`, issuer); err != nil {
		t.Fatal(err)
	}

	if export := exportOf(t, s, Of(anna.actor())); strings.Contains(export, `"former"`) {
		t.Errorf("a key that names only an address of two people is in the export: %s", export)
	}
}

func TestCLocale(t *testing.T) {
	t.Parallel()

	pool := freshDatabase(t, " TEMPLATE template0 ENCODING 'UTF8' LOCALE 'C'")

	if _, err := pool.Exec(t.Context(), `INSERT INTO auth_session (token_hash, subject, issuer, name, admin, id_token, expires_at, email, person_id)
		VALUES (sha256('x'), 'other', $1, 'Özlem Ay', false, 'x', now(), 'ÖZLEM@example.org', 'other-id'),
			(sha256('y'), $2, $1, $3, false, 'y', now(), $4, $5)`, issuer, anna.subject(), anna.name, anna.email(), anna.journalID()); err != nil {
		t.Fatal(err)
	}

	s := New(pool, nil, nil, "EUR", slog.New(slog.DiscardHandler))

	for _, text := range []string{"özlem", "ÖZLEM AY", "özlem@"} {
		if found, err := s.Search(t.Context(), text); err != nil || len(found.SignIns) != 1 || found.SignIns[0].Subject != "other" {
			t.Errorf("Search(%q) = %+v, %v", text, found.SignIns, err)
		}
	}

	if _, err := pool.Exec(t.Context(), `INSERT INTO person_request (kind, actor, actor_subject, actor_issuer, reason)
		VALUES ('export', $1, $2, $3, 'asked by ÖZLEM AY today')`, anna.name, anna.subject(), issuer); err != nil {
		t.Fatal(err)
	}

	if export := exportOf(t, s, Of(anna.actor())); !strings.Contains(export, "asked by [removed] today") {
		t.Errorf("a name in other case stays in a text: %s", export)
	}
}

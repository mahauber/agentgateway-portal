//go:build integration

package people

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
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

func bothLanes(t *testing.T, s *Service, compressed bool) map[string]func(marked, func() io.Writer) error {
	t.Helper()

	return map[string]func(marked, func() io.Writer) error{
		"own": func(m marked, begin func() io.Writer) error {
			return s.Export(t.Context(), Of(m.actor()), compressed, begin)
		},
		"admin": func(m marked, begin func() io.Writer) error {
			return s.ExportFor(t.Context(), anna.confirmed(), m.actor(), "r", compressed, func(int64) io.Writer { return begin() })
		},
	}
}

func TestExport_slowClient(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	s := New(pool, []Gateway{{Name: "default", Keys: keyService(t, newClient(t))}}, nil, "EUR", slog.New(slog.DiscardHandler))
	manyCalls(t, s, 20_000)

	for name, export := range bothLanes(t, s, false) {
		slow := stopped{reached: make(chan struct{}), leave: make(chan struct{})}
		done := make(chan error, 1)

		go func() { done <- export(anna, func() io.Writer { return slow }) }()

		<-slow.reached

		if n := pool.Stat().AcquiredConns(); n != 0 {
			t.Errorf("%s: %d connections are held while the client reads", name, n)
		}

		if err := export(bob, func() io.Writer { return io.Discard }); err != nil {
			t.Errorf("%s: someone else's export beside the slow client = %v", name, err)
		}

		if err := export(anna, neverBegins(t)); !errors.Is(err, ErrBusy) {
			t.Errorf("%s: a second export of the slow client = %v, want ErrBusy", name, err)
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

	lanes := bothLanes(t, s, true)
	discard := func() io.Writer { return io.Discard }

	for name, other := range map[string]string{"own": "admin", "admin": "own"} {
		done := make(chan error, largestFiles)
		slow := make([]stopped, largestFiles)

		for i := range slow {
			slow[i] = stopped{reached: make(chan struct{}), leave: make(chan struct{})}

			go func() {
				done <- lanes[name](marked{prefix: "slow" + strconv.Itoa(i), name: "Slow"}, func() io.Writer { return slow[i] })
			}()

			select {
			case <-slow[i].reached:
			case err := <-done:
				t.Fatalf("%s: slow export %d = %v", name, i+1, err)
			}
		}

		if err := lanes[name](bob, neverBegins(t)); !errors.Is(err, ErrBusy) {
			t.Errorf("%s: an export while the memory is full = %v, want ErrBusy", name, err)
		}

		if err := lanes[other](bob, discard); err != nil {
			t.Errorf("%s: an export of the other kind while the memory is full = %v", name, err)
		}

		for i := range slow {
			close(slow[i].leave)

			if err := <-done; err != nil {
				t.Error(err)
			}
		}

		for range largestFiles + 1 {
			if err := lanes[name](bob, discard); err != nil {
				t.Errorf("%s: an export after the memory was freed = %v", name, err)
			}
		}
	}
}

func TestLatin1(t *testing.T) {
	t.Parallel()

	s := New(freshDatabase(t, " TEMPLATE template0 ENCODING 'LATIN1' LOCALE 'C'"), nil, nil, "EUR", slog.New(slog.DiscardHandler))

	if err := s.Export(t.Context(), Of(anna.actor()), true, neverBegins(t)); !errors.Is(err, ErrDatabase) {
		t.Errorf("Export() = %v, want ErrDatabase", err)
	}

	if _, err := s.Search(t.Context(), "anna"); !errors.Is(err, ErrDatabase) {
		t.Errorf("Search() = %v, want ErrDatabase", err)
	}
}

func TestExport_requestForAKey(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	service := keyService(t, newClient(t))
	owner := identity.Contact{Kind: identity.ContactPerson, Email: anna.email(), Name: anna.name}
	_, _, err := service.Create(t.Context(), bob.actor(), keys.CreateInput{Name: "former", Settings: settings(owner, "p")})

	if err = errors.Join(err, service.Revoke(t.Context(), bob.actor(), "former", keys.RevokeInput{Reason: "left", ConfirmName: "former"})); err != nil {
		t.Fatal(err)
	}

	s := New(pool, []Gateway{{Name: "default", Keys: service}}, nil, "EUR", slog.New(slog.DiscardHandler))
	note := "was also found with a sign-in that is not among its ids"
	ask := func(gateway, key, subject string) {
		t.Helper()

		if _, err := pool.Exec(t.Context(), `INSERT INTO budget_request (gateway, month, requester, requester_subject, requester_issuer, target_kind,
				descriptor, budget_values, units, reason, state, decided_at)
			VALUES ($1, '2026-12', 'x', $2, $3, 'key', '{}', ARRAY[$4], 1, 'r', 'declined', now())`, gateway, subject, issuer, key); err != nil {
			t.Fatal(err)
		}
	}

	ask("default", "former", anna.subject())
	ask("remote", "former", "olga")
	ask("default", "another", "olga")

	export := exportOf(t, s, Of(anna.actor()))
	if !strings.Contains(export, `"key":"former","revision"`) || strings.Contains(export, note) {
		t.Errorf("a key of the address is missing while nobody else asked for it: %s", export)
	}

	ask("default", "former", "olga")

	for _, p := range []Person{Of(anna.actor()), anna.confirmed()} {
		if export := exportOf(t, s, p); strings.Contains(export, `"key":"former","revision"`) || !strings.Contains(export, note) {
			t.Errorf("a key someone else asked more budget for as its owner is in the export, or it does not say so: %s", export)
		}
	}
}

func TestExport_addressWithAnotherName(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	service := keyService(t, newClient(t))
	owner := identity.Contact{Kind: identity.ContactPerson, Email: anna.email(), Name: "Eins, Anna"}

	if _, _, err := service.Create(t.Context(), bob.actor(), keys.CreateInput{Name: "tablet", Settings: settings(owner, "p")}); err != nil {
		t.Fatal(err)
	}

	s := New(pool, []Gateway{{Name: "default", Keys: service}}, nil, "EUR", slog.New(slog.DiscardHandler))
	confirmed := anna.confirmed()
	confirmed.Names = []string{" eins, ANNA "}

	for name, tt := range map[string]struct {
		person        Person
		keys, actions int
		doubt, named  bool
	}{
		"an admin's export":             {anna.confirmed(), 0, 0, true, false},
		"with the spelling confirmed":   {confirmed, 1, 1, false, true},
		"the export of the key's owner": {Of(anna.actor()), 1, 0, true, false},
	} {
		export := exportOf(t, s, tt.person)

		if got := len(partOf(t, export, "keys")); got != tt.keys {
			t.Errorf("%s: %d keys, want %d", name, got, tt.keys)
		}

		if got := len(partOf(t, export, "key_actions")); got != tt.actions {
			t.Errorf("%s: %d actions, want %d", name, got, tt.actions)
		}

		if doubt := strings.Contains(export, "or with another name"); doubt != tt.doubt || strings.Contains(export, `"name":"Eins, Anna"`) != tt.named {
			t.Errorf("%s: says that something is left out: %t, want %t: %s", name, doubt, tt.doubt, export)
		}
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

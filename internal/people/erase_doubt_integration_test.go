//go:build integration

package people

import (
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
)

const sharedDesk = "desk@example.org"

func olga(names ...string) Person {
	return Person{SignIns: []SignIn{{Subject: "olga-subject", Issuer: issuer}}, Emails: []string{sharedDesk}, Names: names}
}

type oneGateway struct {
	*clocked

	keys *keys.Service
}

func withOlga(t *testing.T) oneGateway {
	t.Helper()

	pool, client := freshPool(t), newClient(t)
	service := keyService(t, client)
	c := &clocked{at: time.Now()}
	c.filled = filled{Service: New(pool, []Gateway{{Name: "default", Keys: service}}, nil, "EUR", quietLog()), pool: pool}
	c.objects = append(c.objects, client)
	c.Service.now = c.now

	execAll(t, pool, `INSERT INTO auth_session (token_hash, subject, issuer, name, admin, id_token, expires_at, email)
		VALUES (sha256('olga'), 'olga-subject', '`+issuer+`', 'Olga Neu', false, 'x', now(), '`+sharedDesk+`')`)

	return oneGateway{clocked: c, keys: service}
}

func (g oneGateway) endedKey(t *testing.T, name, owner string) {
	t.Helper()

	contact := identity.Contact{Kind: identity.ContactPerson, Email: sharedDesk, Name: owner}
	_, _, err := g.keys.Create(t.Context(), bob.actor(), keys.CreateInput{Name: name, Settings: settings(contact, "ask "+sharedDesk)})

	if err = errors.Join(err, g.keys.Revoke(t.Context(), bob.actor(), name, keys.RevokeInput{Reason: "moved", ConfirmName: name})); err != nil {
		t.Fatal(err)
	}
}

func TestErasure_reusedAddress(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		owner     string
		person    Person
		changed   bool
		byAddress []AddressKey
	}{
		"the name of someone else": {"Oskar Alt", olga("Neu, Olga"), false, []AddressKey{}},
		"no name":                  {"", olga(), true, []AddressKey{{Gateway: "default", Key: "first"}}},
		"the person's name":        {"olga neu", olga(), true, []AddressKey{}},
		"a spelling not confirmed": {"Neu, Olga", olga(), false, []AddressKey{}},
		"a confirmed spelling":     {"Neu, Olga", olga("O. Neu", " neu, OLGA"), true, []AddressKey{{Gateway: "default", Key: "first"}}},
		"someone else's confirmed": {"Oskar Alt", olga("Oskar Alt"), true, []AddressKey{{Gateway: "default", Key: "first"}}},
		"a recorded one confirmed": {"Olga Neu", olga("Olga Neu"), true, []AddressKey{}},
		"the address as its name":  {"Desk@example.org", olga(), true, []AddressKey{{Gateway: "default", Key: "first"}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			g := withOlga(t)
			g.endedKey(t, "first", tt.owner)

			stored := g.objectsStored(t)

			preview, err := g.PreviewErasure(t.Context(), tt.person, KeepActions, "", bob.actor())
			if err != nil || !reflect.DeepEqual(preview.ByAddress, tt.byAddress) || (preview.Left["shared_address"] == 0) != tt.changed || (preview.Counts["key_actions"] > 0) != tt.changed {
				t.Errorf("PreviewErasure() = %+v, %v", preview, err)
			}

			e := g.start(t, tt.person, KeepActions)

			if err := g.Erase(t.Context()); err != nil {
				t.Fatal(err)
			}

			if (g.objectsStored(t) != stored) != tt.changed {
				t.Errorf("changed by the first pass: %t, want %t", !tt.changed, tt.changed)
			}

			g.endedKey(t, "second", tt.owner)

			later := g.objectsStored(t)
			done := g.toTheEnd(t, e.ID)
			after := g.objectsStored(t)

			if row := listOf[string](t, g.pool, `SELECT to_jsonb(p)::text FROM person_request p`)[0]; strings.Contains(strings.ToLower(row), "neu") {
				t.Errorf("the record holds a name at the end: %s", row)
			}

			if !tt.changed {
				if after != later || done.Left["shared_address"] == 0 {
					t.Errorf("the keys of the address's new owner changed, left %v:\n%s", done.Left, after)
				}

				return
			}

			if strings.Contains(strings.ToLower(after), sharedDesk) || done.Left["shared_address"] != 0 {
				t.Errorf("the address of the person stays, left %v:\n%s", done.Left, after)
			}
		})
	}
}

func TestReason_holdsARecordedName(t *testing.T) {
	t.Parallel()

	g := withOlga(t)
	g.endedKey(t, "first", "Oskar Alt")

	stored := g.stored(t)
	export := func(reason string) error {
		return g.ExportFor(t.Context(), olga(), bob.actor(), reason, false, func(int64) io.Writer { return io.Discard })
	}

	for _, reason := range []string{"Olga Neu left the company", "for neu, OLGA.", "desk of Oskar Alt", "from " + sharedDesk} {
		_, previewed := g.PreviewErasure(t.Context(), olga(), KeepActions, reason, bob.actor())
		_, started := g.StartErasure(t.Context(), olga(), KeepActions, reason, bob.actor())

		for what, err := range map[string]error{"a preview": previewed, "a start": started, "an export": export(reason)} {
			if _, ok := errors.AsType[*InvalidError](err); !ok || !errors.Is(err, ErrReasonNames) {
				t.Errorf("%s for %q = %v, want it refused", what, reason, err)
			}
		}
	}

	if g.stored(t) != stored {
		t.Error("a refused reason was stored")
	}

	if err := export("Case Neu 7, Olgas desk"); err != nil {
		t.Errorf("an export for a reason with other words = %v", err)
	}
}

func TestErasure_contestedAfterTheStart(t *testing.T) {
	t.Parallel()

	for name, appear := range map[string]func(*testing.T, oneGateway){
		"in a session": func(t *testing.T, g oneGateway) {
			t.Helper()
			execAll(t, g.pool, `INSERT INTO auth_session (token_hash, subject, issuer, name, admin, id_token, expires_at, email)
				VALUES (sha256('oskar'), 'oskar-subject', '`+issuer+`', 'Oskar Alt', false, 'x', now(), '`+sharedDesk+`')`)
		},
		"as someone who was erased meanwhile": func(t *testing.T, g oneGateway) {
			t.Helper()

			given := revisionOf(bob, bob, bob, "r")
			for _, state := range []string{"revision.change.before", "revision.change.after"} {
				given[state+".owner.email"], given[state+".owner.name"] = sharedDesk, ""
				given[state+".owner.subject"], given[state+".owner.issuer"] = "", ""
				given[state+".signins.subject"], given[state+".signins.name"] = ErasedPerson, ""
			}

			addRevision(t, g.objects[0], 90, bob, given)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			g := withOlga(t)
			g.endedKey(t, "first", "")

			e := g.start(t, olga(), KeepActions)

			appear(t, g)

			stored := g.objectsStored(t)

			if err := g.Erase(t.Context()); err != nil {
				t.Fatal(err)
			}

			execAll(t, g.pool, `DELETE FROM auth_session`)

			if done := g.toTheEnd(t, e.ID); done.Left["shared_address"] == 0 || g.objectsStored(t) != stored {
				t.Errorf("an address of someone else found after the start was erased, left %v", done.Left)
			}
		})
	}
}

func TestErasure_unknownIDs(t *testing.T) {
	t.Parallel()

	c := fillToErase(t)

	execAll(t, c.pool, `INSERT INTO person_request (kind, actor, actor_subject, actor_issuer, reason, state, done_at)
			VALUES ('export', 'Bob', 'bob-subject', 'i', 'Asked by marketing, helpinfo@example.org and the salesteam', 'done', now())`,
		`INSERT INTO budget_audit (gateway, kind, actor, actor_subject, descriptor, budget_values, month, reason)
			VALUES ('default', 'amount', 'Bob', 'bob-subject', '{tier,user}', '{salesteam,only-budget}', '2026-01', '')`)

	unknown := Person{
		JournalIDs: []string{"marketing", "salesteam"}, SignIns: []SignIn{{Subject: anna.subject(), Issuer: "https://other.example"}}, Emails: []string{"info@example.org"},
	}
	p := anna.confirmed()
	p.JournalIDs = append(p.JournalIDs, append([]string{"only-budget"}, unknown.JournalIDs...)...)
	p.SignIns = append(p.SignIns, unknown.SignIns...)
	p.Emails = append(p.Emails, unknown.Emails...)

	expected, err := c.PreviewErasure(t.Context(), anna.confirmed(), KeepActions, "", carla.actor())
	if err != nil {
		t.Fatal(err)
	}

	preview, err := c.PreviewErasure(t.Context(), p, KeepActions, "", carla.actor())
	if err != nil || !reflect.DeepEqual(preview.Unknown, unknown) || preview.Counts["person_requests"] != expected.Counts["person_requests"] {
		t.Errorf("PreviewErasure() = %+v, %v; want %+v unknown and no text changed for them", preview, err, unknown)
	}

	stored := c.stored(t)

	_, err = c.StartErasure(t.Context(), p, KeepActions, "Case 1", carla.actor())
	if refused, ok := errors.AsType[*UnknownError](err); !ok || !reflect.DeepEqual(refused.IDs, unknown) {
		t.Errorf("StartErasure() = %v, want the unknown ids", err)
	}

	if c.stored(t) != stored {
		t.Error("a refused start changed something")
	}

	execAll(t, c.pool, `INSERT INTO person_request (kind, actor, actor_subject, actor_issuer, reason, state, done_at)
			VALUES ('export', 'Bob', 'bob-subject', 'i', 'Asked by Anna.Alt@example.org.', 'done', now())`)

	c.start(t, Person{Emails: []string{"anna.alt@example.org"}}, KeepActions)

	if err := c.Erase(t.Context()); err != nil {
		t.Fatal(err)
	}

	if n := number1(t, c.pool, `SELECT count(*) FROM person_request WHERE reason = 'Asked by [removed].'`); n != 1 {
		t.Errorf("%d texts without the address that only a text held, want 1", n)
	}
}

func TestPreviewErasure_names(t *testing.T) {
	t.Parallel()

	c := fillToErase(t)
	p := anna.confirmed()
	p.JournalIDs = append(p.JournalIDs, bob.journalID(), "typed-wrong")

	execAll(t, c.pool, `INSERT INTO auth_session (token_hash, subject, issuer, name, admin, id_token, expires_at, email, person_id)
		VALUES (sha256('x'), 'other', '`+issuer+`', 'Dora Vier', false, 'x', now(), 'ANNA@example.org', 'anna-journal')`)

	preview, err := c.PreviewErasure(t.Context(), p, KeepActions, "", carla.actor())
	if err != nil {
		t.Fatal(err)
	}

	expected := []NamedID{
		{Kind: KindJournalID, ID: anna.journalID(), Names: []string{anna.name, "Dora Vier"}},
		{Kind: KindJournalID, ID: bob.journalID(), Names: []string{bob.name}},
		{Kind: KindJournalID, ID: "typed-wrong", Names: []string{}},
		{Kind: KindSignIn, ID: anna.subject(), Issuer: issuer, Names: []string{anna.name}},
		{Kind: KindEmail, ID: anna.email(), Names: []string{anna.name, "Dora Vier"}},
	}
	if !reflect.DeepEqual(preview.Names, expected) {
		t.Errorf("names\n%+v\nwant\n%+v", preview.Names, expected)
	}
}

func TestErasure_missingGateway(t *testing.T) {
	t.Parallel()

	c := fillToErase(t)
	e := c.start(t, anna.confirmed(), KeepActions)

	if err := c.Erase(t.Context()); err != nil {
		t.Fatal(err)
	}

	if got := c.byID(t, e.ID); got.Left["missing_gateways"] != 0 {
		t.Errorf("left with every gateway = %v", got.Left)
	}

	c.gateways = c.gateways[:1]

	if done := c.toTheEnd(t, e.ID); done.State != "done" || done.Left["missing_gateways"] != 1 {
		t.Errorf("without a gateway %+v, want it to say that one is missing", done)
	}
}

func TestErasure_idInTwoEntries(t *testing.T) {
	t.Parallel()

	c := fillToErase(t)

	execAll(t, c.pool, `INSERT INTO budget_audit (gateway, kind, actor, actor_subject, descriptor, budget_values, month, reason)
		VALUES ('default', 'amount', 'Bob', 'bob-subject', '{tier,user}', '{anna-journal,anna-journal}', '2026-01', 'both')`)

	c.start(t, anna.confirmed(), KeepActions)

	if err := c.Erase(t.Context()); err != nil {
		t.Fatal(err)
	}

	if got := listOf[string](t, c.pool, `SELECT array_to_string(budget_values, ' ') FROM budget_audit WHERE reason = 'both'`)[0]; got != "anna-journal erased" {
		t.Errorf("values = %q, want the tier kept and the person replaced", got)
	}
}

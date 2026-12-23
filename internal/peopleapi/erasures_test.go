package peopleapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/people"
)

func (f *fakePeople) PreviewErasure(_ context.Context, p people.Person, actions people.Actions, reason string, by identity.Actor) (people.Preview, error) {
	f.person, f.actions, f.reason, f.by = p, actions, reason, by

	return f.preview, f.err
}

func (f *fakePeople) StartErasure(_ context.Context, p people.Person, actions people.Actions, reason string, by identity.Actor) (people.Erasure, error) {
	f.person, f.actions, f.reason, f.by = p, actions, reason, by
	f.exports++

	return f.erasure, f.err
}

func (f *fakePeople) Erasures(context.Context) ([]people.Erasure, error) {
	return []people.Erasure{f.erasure}, f.err
}

const erasureBody = `{"journal_ids":["oid-2"],"sign_ins":[{"subject":"sub-2","issuer":"https://id.example"}],"emails":["e@example.org"],"names":["Two, E"],"reason":"Case 1"`

func TestErasures_answers(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 12, 23, 11, 0, 0, 0, time.FixedZone("", 3600))
	f := &fakePeople{
		preview: people.Preview{
			Counts: people.Counts{"calls": 3}, Left: people.Counts{}, Blocked: []people.Blocker{{Code: people.BlockedByKey, Gateway: "default", Key: "k"}},
			Unknown: people.Person{JournalIDs: []string{"oid-2"}}, ByAddress: []people.AddressKey{{Gateway: "default", Key: "k"}},
			Names: []people.NamedID{
				{Kind: people.KindJournalID, ID: "oid-2", Names: []string{"E. Two"}}, {Kind: people.KindSignIn, ID: "sub-2", Issuer: "https://id.example"},
			},
		},
		erasure: people.Erasure{
			ID: 4, Created: at, Actor: "admin1", Subject: "sub-admin1", Reason: "Case 1", State: "open", Actions: people.KeepActions,
			ErasedID: "erased-1", Counts: people.Counts{}, Left: people.Counts{}, NextPass: &at, Errors: people.Counts{"gateway_unavailable": 1},
		},
	}
	expected := people.Person{
		JournalIDs: []string{"oid-2"}, SignIns: []people.SignIn{{Subject: "sub-2", Issuer: "https://id.example"}}, Emails: []string{"e@example.org"},
		Names: []string{"Two, E"},
	}

	w := send(t, f, &admin, http.MethodPost, "/api/v1/erasures", erasureBody+`,"preview":true}`, nil)
	if w.Code != http.StatusOK || w.Body.String() != `{"counts":{"calls":3},"left":{},"blocked":[{"code":"working_key","gateway":"default","key":"k"}],`+
		`"unknown":{"journal_ids":["oid-2"],"sign_ins":[],"emails":[]},"by_address":[{"gateway":"default","key":"k"}],`+
		`"names":[{"kind":"journal_id","id":"oid-2","names":["E. Two"]},{"kind":"sign_in","id":"sub-2","issuer":"https://id.example","names":[]}]}` ||
		f.exports != 0 || f.by.Subject != admin.Subject || f.actions != people.KeepActions || !reflect.DeepEqual(f.person, expected) {
		t.Errorf("preview = %d %s with %+v", w.Code, w.Body.String(), f)
	}

	entry := `{"id":4,"created":"2026-12-23T10:00:00Z","by":{"name":"admin1","subject":"sub-admin1"},"reason":"Case 1","state":"open","actions":"keep",` +
		`"erased_id":"erased-1","counts":{},"left":{},"passes":0,"first_pass_at":null,"last_pass_at":null,"next_pass_at":"2026-12-23T10:00:00Z","done_at":null,"errors":{"gateway_unavailable":1}}`

	w = send(t, f, &admin, http.MethodPost, "/api/v1/erasures", erasureBody+`,"actions":"replace"}`, nil)
	if w.Code != http.StatusAccepted || w.Body.String() != `{"erasure":`+entry+`}` {
		t.Errorf("erasure = %d %s", w.Code, w.Body.String())
	}

	if f.exports != 1 || f.actions != people.ReplaceActions || f.by.Subject != admin.Subject {
		t.Errorf("erasure started with %+v", f)
	}

	w = send(t, f, &admin, http.MethodGet, "/api/v1/erasures", "", nil)
	expectList(t, w, entry)
}

func expectList(t *testing.T, w *httptest.ResponseRecorder, entry string) {
	t.Helper()

	if w.Code != http.StatusOK || w.Body.String() != `{"erasures":[`+entry+`]}` {
		t.Errorf("list = %d %s", w.Code, w.Body.String())
	}
}

func TestErasures_refusals(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, body string
		err        error
		status     int
		text       string
	}{
		{"no reason", `{"journal_ids":["a"]}`, nil, http.StatusBadRequest, "reason is required"},
		{"an unknown member", erasureBody + `,"force":true}`, nil, http.StatusBadRequest, "not the expected JSON object"},
		{"invalid", erasureBody + `}`, &people.InvalidError{Err: people.ErrReasonNames}, http.StatusBadRequest, "must not name the person"},
		{
			"unknown ids", erasureBody + `}`, &people.UnknownError{IDs: people.Person{JournalIDs: []string{"marketing"}}},
			http.StatusBadRequest, `"unknown":{"journal_ids":["marketing"],"sign_ins":[],"emails":[]}`,
		},
		{"open", erasureBody + `}`, people.ErrErasureOpen, http.StatusConflict, `"conflict"`},
		{
			"blocked", erasureBody + `}`, &people.BlockedError{Blockers: []people.Blocker{{Code: people.BlockedByRequest, Gateway: "default", Request: 7}}},
			http.StatusConflict, `"blocked":[{"code":"open_request","gateway":"default","request":7}]`,
		},
		{"a cluster down", erasureBody + `}`, &people.UnavailableError{Gateway: "remote", Err: errors.New("dial 10.0.0.1")}, http.StatusServiceUnavailable, "The gateway remote cannot be read"},
		{"the database", erasureBody + `}`, people.ErrDatabase, http.StatusNotImplemented, "UTF8"},
	} {
		f := &fakePeople{err: tt.err}

		w := send(t, f, &admin, http.MethodPost, "/api/v1/erasures", tt.body, nil)
		if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.text) || strings.Contains(w.Body.String(), "10.0.0.1") || tt.err == nil && f.exports > 0 {
			t.Errorf("%s = %d %s", tt.name, w.Code, w.Body.String())
		}
	}

	if w := send(t, &fakePeople{}, &employee, http.MethodPost, "/api/v1/erasures", erasureBody+`}`, nil); w.Code != http.StatusForbidden {
		t.Errorf("an erasure by someone who is no admin = %d", w.Code)
	}
}

package peopleapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/people"
)

type erasureRequest struct {
	JournalIDs []string        `json:"journal_ids"`
	SignIns    []people.SignIn `json:"sign_ins"`
	Emails     []string        `json:"emails"`
	Names      []string        `json:"names"`
	Actions    people.Actions  `json:"actions"`
	Reason     string          `json:"reason"`
	Preview    bool            `json:"preview"`
}

type byJSON struct {
	Name    string `json:"name"`
	Subject string `json:"subject"`
}

type erasureJSON struct {
	ID        int64          `json:"id"`
	Created   time.Time      `json:"created"`
	By        byJSON         `json:"by"`
	Reason    string         `json:"reason"`
	State     string         `json:"state"`
	Actions   people.Actions `json:"actions"`
	ErasedID  string         `json:"erased_id,omitzero"`
	Counts    people.Counts  `json:"counts"`
	Left      people.Counts  `json:"left"`
	Passes    int            `json:"passes"`
	FirstPass *time.Time     `json:"first_pass_at"`
	LastPass  *time.Time     `json:"last_pass_at"`
	NextPass  *time.Time     `json:"next_pass_at"`
	Done      *time.Time     `json:"done_at"`
	Errors    people.Counts  `json:"errors"`
}

func erasureOf(e people.Erasure) erasureJSON {
	return erasureJSON{
		ID: e.ID, Created: e.Created.UTC(), By: byJSON{Name: e.Actor, Subject: e.Subject}, Reason: e.Reason, State: e.State,
		Actions: e.Actions, ErasedID: e.ErasedID, Counts: e.Counts, Left: e.Left, Passes: e.Passes, FirstPass: utc(e.FirstPass),
		LastPass: utc(e.LastPass), NextPass: utc(e.NextPass), Done: utc(e.Done), Errors: e.Errors,
	}
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}

	return new(t.UTC())
}

func (a *API) erasures(w http.ResponseWriter, r *http.Request) {
	list, err := a.people.Erasures(r.Context())
	if err != nil {
		a.fail(w, r, "erasures", err)

		return
	}

	out := make([]erasureJSON, 0, len(list))
	for _, e := range list {
		out = append(out, erasureOf(e))
	}

	writeJSON(w, http.StatusOK, map[string][]erasureJSON{"erasures": out})
}

func (a *API) erase(w http.ResponseWriter, r *http.Request, actor identity.Actor) {
	var in erasureRequest
	if !readBody(w, r, &in) {
		return
	}

	if in.Actions == "" {
		in.Actions = people.KeepActions
	}

	if problem := checkReason(in.Reason); problem != "" && (!in.Preview || in.Reason != "") {
		writeError(w, http.StatusBadRequest, "invalid", problem)

		return
	}

	p := people.Person{JournalIDs: in.JournalIDs, SignIns: in.SignIns, Emails: in.Emails, Names: in.Names}

	if in.Preview {
		preview, err := a.people.PreviewErasure(r.Context(), p, in.Actions, in.Reason, actor)
		if err != nil {
			a.refuse(w, r, err)

			return
		}

		writeJSON(w, http.StatusOK, preview)

		return
	}

	e, err := a.people.StartErasure(r.Context(), p, in.Actions, in.Reason, actor)
	if err != nil {
		a.refuse(w, r, err)

		return
	}

	a.log.InfoContext(r.Context(), "erasure started", "actor", actor.Name, "subject", actor.Subject, "id", e.ID)
	writeJSON(w, http.StatusAccepted, map[string]erasureJSON{"erasure": erasureOf(e)})
}

func (a *API) refuse(w http.ResponseWriter, r *http.Request, err error) {
	if blocked, ok := errors.AsType[*people.BlockedError](err); ok {
		var out struct {
			errorJSON

			Blocked []people.Blocker `json:"blocked"`
		}

		out.Error.Code = "blocked"
		out.Error.Message = "The person owns a key that still works or has an open budget request of this month. Settle that first."
		out.Blocked = blocked.Blockers
		writeJSON(w, http.StatusConflict, out)

		return
	}

	if unknown, ok := errors.AsType[*people.UnknownError](err); ok {
		var out struct {
			errorJSON

			Unknown people.Person `json:"unknown"`
		}

		out.Error.Code = "unknown_ids"
		out.Error.Message = "These ids match no call, sign-in, owner or budget. Correct them or leave them out."
		out.Unknown = unknown.IDs
		writeJSON(w, http.StatusBadRequest, out)

		return
	}

	if invalid, ok := errors.AsType[*people.InvalidError](err); ok {
		writeError(w, http.StatusBadRequest, "invalid", invalid.Error())

		return
	}

	if errors.Is(err, people.ErrErasureOpen) {
		writeError(w, http.StatusConflict, "conflict", "An erasure of one of these ids is still open.")

		return
	}

	a.fail(w, r, "erasure", err)
}

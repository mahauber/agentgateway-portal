package keysapi

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
)

var monthPattern = regexp.MustCompile(`^[0-9]{4}-(0[1-9]|1[0-2])$`)

type revisionJSON struct {
	Name         string      `json:"name"`
	Revision     int         `json:"revision"`
	Time         time.Time   `json:"time"`
	Actor        string      `json:"actor"`
	ActorSubject string      `json:"actor_subject,omitempty"`
	ActorIssuer  string      `json:"actor_issuer,omitempty"`
	Action       keys.Action `json:"action"`
	Result       keys.Result `json:"result"`
	Change       keys.Change `json:"change"`
	Reason       string      `json:"reason"`
	Message      string      `json:"message,omitempty"`
	Count        int         `json:"count,omitempty"`
	LastTime     time.Time   `json:"last_time,omitzero"`
}

func revisionsJSON(revs []keys.Revision) []revisionJSON {
	out := make([]revisionJSON, 0, len(revs))
	for _, r := range revs {
		out = append(out, revisionJSON{
			Name: r.Key, Revision: r.Number, Time: r.Time.UTC(), Actor: r.Actor,
			ActorSubject: r.ActorSubject, ActorIssuer: r.ActorIssuer,
			Action: r.Action, Result: r.Result, Change: r.Change, Reason: r.Reason, Message: r.Message,
			Count: r.Count, LastTime: r.LastTime.UTC(),
		})
	}

	return out
}

func (h *handler) revisions(w http.ResponseWriter, r *http.Request) ([]keys.Revision, bool) {
	q := r.URL.Query()
	f := keys.AuditFilter{Month: q.Get("month"), Action: q.Get("action"), Actor: q.Get("actor"), Key: q.Get("key")}

	if f.Month != "" && !monthPattern.MatchString(f.Month) {
		h.fail(w, r, &requestError{msg: "month must be YYYY-MM"})

		return nil, false
	}

	revs, err := h.gw.Keys.Audit(r.Context(), f)
	if err != nil {
		h.fail(w, r, err)

		return nil, false
	}

	return revs, true
}

func (h *handler) audit(w http.ResponseWriter, r *http.Request, _ identity.Actor) {
	if revs, ok := h.revisions(w, r); ok {
		writeJSON(w, http.StatusOK, revisionsJSON(revs))
	}
}

func (h *handler) auditCSV(w http.ResponseWriter, r *http.Request, _ identity.Actor) {
	revs, ok := h.revisions(w, r)
	if !ok {
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="audit.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	out := csv.NewWriter(w)
	_ = out.Write([]string{"time", "key", "revision", "actor", "action", "result", "reason", "change", "actor_subject", "actor_issuer", "count", "last_time"})

	for _, rev := range revs {
		change, err := json.Marshal(rev.Change)
		if err != nil {
			change = nil
		}

		_ = out.Write([]string{
			rev.Time.UTC().Format(time.RFC3339),
			defuse(rev.Key),
			strconv.Itoa(rev.Number),
			defuse(rev.Actor),
			defuse(string(rev.Action)),
			defuse(string(rev.Result)),
			defuse(rev.Reason),
			defuse(string(change)),
			defuse(rev.ActorSubject),
			defuse(rev.ActorIssuer),
			strconv.Itoa(max(rev.Count, 1)),
			lastTime(rev),
		})
	}

	out.Flush()
}

func lastTime(rev keys.Revision) string {
	if rev.LastTime.IsZero() {
		return ""
	}

	return rev.LastTime.UTC().Format(time.RFC3339)
}

func defuse(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}

	return s
}

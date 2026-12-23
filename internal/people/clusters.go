package people

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

// UnavailableError is a gateway whose keys, amounts or budget counters cannot be read, so that an
// answer without them would look complete.
type UnavailableError struct {
	Gateway string
	Err     error
}

// Error names the gateway and the cause.
func (e *UnavailableError) Error() string {
	return fmt.Sprintf("people: gateway %s cannot be read: %v", e.Gateway, e.Err)
}

// Unwrap returns the cause.
func (e *UnavailableError) Unwrap() error { return e.Err }

type cluster struct {
	gateway string
	keys.Held
}

func (s *Service) readClusters(ctx context.Context) ([]cluster, error) {
	out := make([]cluster, 0, len(s.gateways))

	for _, g := range s.gateways {
		h, err := g.Keys.Held(ctx)
		if err != nil {
			return nil, &UnavailableError{Gateway: g.Name, Err: err}
		}

		out = append(out, cluster{gateway: g.Name, Held: h})
	}

	return out, nil
}

// The parties of an export: who did something or owns something, as seen from the person.
const (
	partySelf    = "self"
	partyAdmin   = "admin"
	partyOwner   = "owner"
	partyOther   = "other"
	partyGroup   = "group"
	partyPortal  = "portal"
	partyOutside = "outside the portal"
	partyUnknown = "unknown"
)

type contactJSON struct {
	Who     string    `json:"who"`
	Email   string    `json:"email,omitzero"`
	Name    *string   `json:"name,omitzero"`
	Subject string    `json:"subject,omitzero"`
	Issuer  string    `json:"issuer,omitzero"`
	BoundAt time.Time `json:"bound_at,omitzero"`
}

type keyJSON struct {
	Gateway          string       `json:"gateway"`
	Name             string       `json:"name"`
	Owner            contactJSON  `json:"owner"`
	Purpose          *string      `json:"purpose,omitzero"`
	CostCenter       string       `json:"cost_center,omitzero"`
	Models           []string     `json:"models,omitzero"`
	MonthlyBudget    *money.Units `json:"monthly_budget,omitzero"`
	BudgetMode       budget.Mode  `json:"budget_mode,omitzero"`
	Issued           time.Time    `json:"issued,omitzero"`
	Expires          time.Time    `json:"expires,omitzero"`
	MetadataWithheld bool         `json:"metadata_withheld,omitzero"`
}

type keyActionJSON struct {
	Gateway       string         `json:"gateway"`
	Key           string         `json:"key"`
	Revision      int            `json:"revision"`
	Time          time.Time      `json:"time"`
	Action        keys.Action    `json:"action"`
	Result        keys.Result    `json:"result"`
	By            string         `json:"by"`
	ByName        *string        `json:"by_name,omitzero"`
	Role          keys.ActorRole `json:"role,omitzero"`
	Count         int            `json:"count,omitzero"`
	LastTime      time.Time      `json:"last_time,omitzero"`
	OwnerBefore   *contactJSON   `json:"owner_before,omitzero"`
	OwnerAfter    *contactJSON   `json:"owner_after,omitzero"`
	SignIns       []keys.SignIn  `json:"sign_ins,omitzero"`
	Reason        *string        `json:"reason,omitzero"`
	Message       *string        `json:"message,omitzero"`
	TextsWithheld bool           `json:"texts_withheld,omitzero"`
}

type holder struct {
	email string
	SignIn
}

func holdersIn(clusters []cluster) []holder {
	var out []holder

	add := func(email, subject, issuer string) {
		if email != "" && subject != "" && issuer != "" {
			out = append(out, holder{email: email, Subject: subject, Issuer: issuer})
		}
	}

	for _, c := range clusters {
		for _, k := range c.Keys {
			add(k.Owner.Email, k.Owner.Subject, k.Owner.Issuer)
		}

		acted, _ := ownership(c)
		for _, a := range acted {
			add(a.email, a.Subject, a.Issuer)
		}

		for _, r := range c.Revisions {
			for _, st := range statesOf(r) {
				if st.Owner == nil {
					continue
				}

				add(st.Owner.Email, st.Owner.Subject, st.Owner.Issuer)

				for _, in := range st.SignIns {
					add(st.Owner.Email, in.Subject, in.Issuer)
				}
			}
		}
	}

	return out
}

type ownedSince struct {
	owner identity.Contact
	since time.Time
}

type ownerHistory map[string][]ownedSince

func (h ownerHistory) at(key string, t time.Time) identity.Contact {
	var owner identity.Contact

	for _, o := range h[key] {
		if !o.since.After(t) {
			owner = o.owner
		}
	}

	return owner
}

func ownership(c cluster) ([]holder, ownerHistory) {
	var out []holder

	owners, history := firstOwners(c), ownerHistory{}
	for key, o := range owners {
		history[key] = []ownedSince{{owner: o}}
	}

	set := func(r keys.Revision, st *keys.State) {
		if st != nil && st.Owner != nil && *st.Owner != owners[r.Key] {
			owners[r.Key] = *st.Owner
			history[r.Key] = append(history[r.Key], ownedSince{owner: *st.Owner, since: r.Time})
		}
	}

	for _, r := range c.Revisions {
		set(r, r.Change.Before)

		if o := owners[r.Key]; o.Kind == identity.ContactPerson && mayActAsOwner(r) || isNamed(o, r.Actor) {
			out = append(out, holder{email: o.Email, Subject: r.ActorSubject, Issuer: r.ActorIssuer})
		}

		if st := r.Change.After; st != nil && st.Owner != nil && isNamed(*st.Owner, r.Actor) {
			out = append(out, holder{email: st.Owner.Email, Subject: r.ActorSubject, Issuer: r.ActorIssuer})
		}

		if r.Result == keys.ResultDone {
			set(r, r.Change.After)
		}
	}

	return out, history
}

func isNamed(c identity.Contact, name string) bool {
	return c.Email != "" && c.Name != "" && strings.EqualFold(c.Name, name)
}

func firstOwners(c cluster) map[string]identity.Contact {
	out := map[string]identity.Contact{}

	for _, r := range c.Revisions {
		for _, st := range statesOf(r) {
			if _, known := out[r.Key]; !known && st.Owner != nil {
				out[r.Key] = *st.Owner
			}
		}
	}

	for _, k := range c.Keys {
		if _, known := out[k.Name]; !known {
			out[k.Name] = k.Owner
		}
	}

	return out
}

func mayActAsOwner(r keys.Revision) bool {
	if r.ActorRole != "" {
		return r.ActorRole == keys.RoleOwner
	}

	switch r.Action {
	case keys.ActionRotated, keys.ActionPreviousRevoked, keys.ActionRevoked:
		return true
	case keys.ActionUpdated:
		return r.Change.Before == nil || r.Change.After == nil || onlyAlertsChanged(*r.Change.Before, *r.Change.After)
	case keys.ActionCreated, keys.ActionExpired, keys.ActionRemoved, keys.ActionRotationDue, keys.ActionOwnerBound,
		keys.ActionOwnerUnbound, keys.ActionOwnerAmbiguous:
	}

	return false
}

func onlyAlertsChanged(before, after keys.State) bool {
	before.Alerts, after.Alerts = nil, nil

	return reflect.DeepEqual(before, after)
}

func statesOf(r keys.Revision) []keys.State {
	var out []keys.State

	for _, st := range []*keys.State{r.Change.Before, r.Change.After} {
		if st != nil {
			out = append(out, *st)
		}
	}

	return out
}

func (d *document) contest(holders []holder) {
	for _, h := range holders {
		if d.person.hasEmail(h.email) && !d.person.signedIn(h.Subject, h.Issuer) && (!d.resumed || h.Subject != ErasedPerson) {
			d.contested = append(d.contested, h.email)
		}
	}
}

func (d *document) owned(c identity.Contact) bool {
	return d.person.owns(c) && (c.Subject != "" || !d.isShared(c))
}

func (d *document) reachesGroup(c identity.Contact) bool {
	return d.person.reachesGroup(c) && !d.isShared(c)
}

func (d *document) isShared(c identity.Contact) bool {
	shared := containsFold(d.contested, c.Email)
	d.shared = d.shared || shared

	return shared
}

func (d *document) readKeys(clusters []cluster) {
	for _, c := range clusters {
		if c.UnreadableSecrets > 0 {
			d.incomplete = append(d.incomplete, fmt.Sprintf(
				"%d key Secrets of gateway %s cannot be read; whether they name the person is not known.", c.UnreadableSecrets, c.gateway))
		}

		if c.UnreadableRevisions > 0 {
			d.incomplete = append(d.incomplete, fmt.Sprintf(
				"%d revisions of gateway %s cannot be read; whether they name the person is not known.", c.UnreadableRevisions, c.gateway))
		}

		for _, k := range c.Keys {
			d.addKey(c.gateway, k)
		}

		for _, r := range c.Revisions {
			d.addRevision(c.gateway, r)
		}
	}
}

func (d *document) addKey(gateway string, k keys.Key) {
	d.words.isOther(k.CreatedBy)

	d.shared = d.shared || k.Owner.Ambiguous() && d.person.hasEmail(k.Owner.Email)

	owned := d.owned(k.Owner) || d.person.own && d.person.owns(k.Owner)
	if !owned {
		d.words.isOther(k.Owner.Name, k.Owner.Subject, k.Owner.Email)
	}

	switch {
	case owned:
		out := keyJSON{
			Gateway: gateway, Name: k.Name, Owner: d.contact(partySelf, k.Owner), Purpose: d.words.keep(k.Purpose),
			CostCenter: k.CostCenter, Models: k.Models, BudgetMode: k.BudgetMode, Issued: k.Issued.UTC(), Expires: k.Expires.UTC(),
			MetadataWithheld: len(k.Metadata) > 0,
		}
		if k.MonthlyBudget > 0 {
			out.MonthlyBudget = new(k.MonthlyBudget)
		}

		d.keys = append(d.keys, out)
	case d.reachesGroup(k.Owner):
		d.keys = append(d.keys, keyJSON{Gateway: gateway, Name: k.Name, Owner: contactJSON{Who: partyGroup, Email: k.Owner.Email}})
	}
}

func (d *document) contact(who string, c identity.Contact) contactJSON {
	return contactJSON{Who: who, Email: c.Email, Name: d.words.keepName(c.Name), Subject: c.Subject, Issuer: c.Issuer, BoundAt: c.BoundAt}
}

func (d *document) addRevision(gateway string, r keys.Revision) {
	own := d.person.signedIn(r.ActorSubject, r.ActorIssuer)

	switch {
	case own:
		d.words.isOwn(r.Actor)
	case r.ActorSubject != "" || r.Actor != keys.SystemActor && r.Actor != keys.PortalActor:
		d.words.isOther(r.Actor, r.ActorSubject)
	}

	before, namedBefore := d.ownerOf(r.Change.Before)
	after, namedAfter := d.ownerOf(r.Change.After)
	signIns := d.signInsOf(r)

	if !own && !namedBefore && !namedAfter && len(signIns) == 0 {
		return
	}

	out := keyActionJSON{
		Gateway: gateway, Key: r.Key, Revision: r.Number, Time: r.Time.UTC(), Action: r.Action, Result: r.Result,
		By: actorOf(r), SignIns: signIns,
	}

	if namedBefore || namedAfter {
		out.OwnerBefore, out.OwnerAfter = before, after
	}

	if own {
		out.By, out.ByName, out.Role, out.Count, out.LastTime = partySelf, d.words.keep(r.Actor), r.ActorRole, r.Count, r.LastTime
		out.Reason, out.Message = d.words.keep(r.Reason), d.words.keep(r.Message)
	} else {
		out.TextsWithheld = r.Reason != "" || r.Message != ""
	}

	d.keyActions = append(d.keyActions, out)
}

func actorOf(r keys.Revision) string {
	switch {
	case r.ActorSubject == "" && (r.Actor == keys.SystemActor || r.Actor == keys.PortalActor):
		return partyPortal
	case r.ActorRole == keys.RoleAdmin:
		return partyAdmin
	case r.ActorRole == keys.RoleOwner:
		return partyOwner
	default:
		return partyUnknown
	}
}

func (d *document) ownerOf(st *keys.State) (*contactJSON, bool) {
	if st == nil || st.Owner == nil {
		return nil, false
	}

	o := *st.Owner
	if d.owned(o) {
		return new(d.contact(partySelf, o)), true
	}

	d.words.isOther(o.Name, o.Subject, o.Email)

	switch {
	case d.reachesGroup(o):
		return &contactJSON{Who: partyGroup, Email: o.Email}, true
	case o.Kind == identity.ContactGroup:
		return &contactJSON{Who: partyGroup}, false
	default:
		return &contactJSON{Who: partyOther}, false
	}
}

func (d *document) signInsOf(r keys.Revision) []keys.SignIn {
	var out []keys.SignIn

	for _, st := range statesOf(r) {
		for _, in := range st.SignIns {
			if d.person.signedIn(in.Subject, in.Issuer) {
				d.words.isOwn(in.Name)
				out = append(out, in)
			} else {
				d.words.isOther(in.Name, in.Subject)
			}
		}
	}

	return out
}

type contactFound struct {
	identity.Contact
	key string
}

func contactsIn(clusters []cluster) []contactFound {
	var out []contactFound

	for _, c := range clusters {
		for _, k := range c.Keys {
			out = append(out, contactFound{Contact: k.Owner, key: c.gateway + "/" + k.Name})
		}

		for _, r := range c.Revisions {
			for _, st := range statesOf(r) {
				if st.Owner != nil {
					out = append(out, contactFound{Contact: *st.Owner, key: c.gateway + "/" + r.Key})
				}
			}
		}
	}

	return slices.DeleteFunc(out, func(c contactFound) bool {
		return c.IsZero() || c.Kind == identity.ContactGroup && c.Email == "" || c.Subject == ErasedPerson
	})
}

func signInsIn(clusters []cluster) []FoundSignIn {
	var out []FoundSignIn

	add := func(subject, issuer, name, email string) {
		if subject != "" && issuer != "" && subject != ErasedPerson {
			out = append(out, FoundSignIn{Subject: subject, Issuer: issuer, Name: name, Email: email})
		}
	}

	for _, c := range contactsIn(clusters) {
		add(c.Subject, c.Issuer, c.Name, c.Email)
	}

	for _, c := range clusters {
		for _, r := range c.Revisions {
			add(r.ActorSubject, r.ActorIssuer, r.Actor, "")

			for _, st := range statesOf(r) {
				for _, in := range st.SignIns {
					add(in.Subject, in.Issuer, in.Name, "")
				}
			}
		}
	}

	return out
}

func compareFold(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) }

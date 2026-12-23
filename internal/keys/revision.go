package keys

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

// Action is what a revision records.
type Action string

// The actions of revisions.
const (
	ActionCreated Action = "created"
	ActionUpdated Action = "updated"
	ActionRotated Action = "rotated"
	ActionRevoked Action = "revoked"
	ActionExpired Action = "expired"
	ActionRemoved Action = "removed"

	ActionPreviousRevoked Action = "previous_revoked"
	ActionRotationDue     Action = "rotation_due"

	ActionOwnerBound     Action = "owner_bound"
	ActionOwnerUnbound   Action = "owner_unbound"
	ActionOwnerAmbiguous Action = "owner_ambiguous"
)

// Result is the outcome of the action of a revision.
type Result string

// The results of revisions. A revision is pending while its Secret is written.
const (
	ResultPending Result = "pending"
	ResultDone    Result = "done"
	ResultRefused Result = "refused"
	ResultFailed  Result = "failed"
)

// ActorRole is the role a person acted in.
type ActorRole string

// The roles of the actor of a revision: RoleAdmin for the admin's actions, RoleOwner for those taken
// AsOwner on the page My usage, whether or not the person is an admin too.
const (
	RoleAdmin ActorRole = "admin"
	RoleOwner ActorRole = "owner"
)

func roleOf(asOwner bool) ActorRole {
	if asOwner {
		return RoleOwner
	}

	return RoleAdmin
}

// State is what a revision records about a key before or after its action.
type State struct {
	Purpose       string       `json:"purpose,omitempty"`
	CostCenter    string       `json:"cost_center,omitempty"`
	Models        []string     `json:"models,omitempty"`
	MonthlyBudget *money.Units `json:"monthly_budget,omitempty"`
	BudgetMode    budget.Mode  `json:"budget_mode,omitempty"`
	// ThrottleRequestsPerMinute is the rate of a key in the budget mode throttle.
	ThrottleRequestsPerMinute int64     `json:"throttle_requests_per_minute,omitempty"`
	Expires                   time.Time `json:"expires,omitzero"`
	RequestsPerMinute         int64     `json:"requests_per_minute,omitempty"`
	TokensPerMinute           int64     `json:"tokens_per_minute,omitempty"`
	Generation                int       `json:"generation,omitempty"`
	OldKeyExpires             time.Time `json:"old_key_expires,omitzero"`
	// RotationIntervalDays is 0 for a key without scheduled rotation.
	RotationIntervalDays *int              `json:"rotation_interval_days,omitempty"`
	RotationDue          time.Time         `json:"rotation_due,omitzero"`
	Owner                *identity.Contact `json:"owner,omitempty"`
	Metadata             map[string]string `json:"metadata,omitempty"`
	// Alerts is absent for a key without an alert channel.
	Alerts *Alerts `json:"alerts,omitempty"`
	// SignIns are the sign-ins an owner_bound revision bound the owner to, or that an
	// owner_ambiguous revision found with the owner's e-mail address.
	SignIns []SignIn `json:"sign_ins,omitempty"`
}

// SignIn is a person signed in to the portal as a revision records it: the subject and issuer of
// the sign-in and the name shown.
type SignIn struct {
	Subject string `json:"subject"`
	Issuer  string `json:"issuer"`
	Name    string `json:"name,omitempty"`
}

// Change is the state of a key before and after the action of a revision.
type Change struct {
	Before *State `json:"before,omitempty"`
	After  *State `json:"after,omitempty"`
}

// Revision is one write action on a key, stored as the ConfigMap vk-<name>.v<N>. Actor is the
// name shown for the person; ActorSubject and ActorIssuer identify the person and are empty in
// revisions of the cleanup loop and in those written before they were recorded, as is ActorRole. A
// refused revision stands for Count refusals (one when Count is zero) of the same action on the
// same key by the same person in the same role with the same message, the first at Time and the
// last at LastTime; Change and Reason are those of the first. Beyond the retention the revisions kept
// of a name without a Secret have no Actor, ActorSubject and ActorIssuer of a person, no owner that
// is a person, no sign-ins, and "[removed]" for e-mail addresses and subjects in their texts.
type Revision struct {
	Key          string    `json:"-"`
	Number       int       `json:"revision"`
	Time         time.Time `json:"time"`
	Actor        string    `json:"actor"`
	ActorSubject string    `json:"actor_subject,omitempty"`
	ActorIssuer  string    `json:"actor_issuer,omitempty"`
	ActorRole    ActorRole `json:"actor_role,omitempty"`
	Action       Action    `json:"action"`
	Result       Result    `json:"result"`
	Change       Change    `json:"change"`
	Reason       string    `json:"reason"`
	Message      string    `json:"message,omitempty"`
	Count        int       `json:"count,omitempty"`
	LastTime     time.Time `json:"last_time,omitzero"`

	obj *corev1.ConfigMap
}

const (
	revisionData     = "revision.json"
	revisionAttempts = 20
	refusalWindow    = 24 * time.Hour
	refusalsPerActor = 50
)

func revisionName(name string, n int) string {
	return fmt.Sprintf("vk-%s.v%d", name, n)
}

func stateOf(v Settings) *State {
	monthly := v.MonthlyBudget
	interval := int(v.RotationInterval / day)

	var owner *identity.Contact

	if !v.Owner.IsZero() {
		o := v.Owner
		owner = &o
	}

	var alerts *Alerts

	if !v.Alerts.IsZero() {
		a := Alerts{Channel: v.Alerts.Channel, BudgetThresholds: slices.Clone(v.Alerts.BudgetThresholds)}
		alerts = &a
	}

	return &State{
		Alerts:                    alerts,
		Owner:                     owner,
		Metadata:                  maps.Clone(v.Metadata),
		Purpose:                   v.Purpose,
		CostCenter:                v.CostCenter,
		Models:                    slices.Clone(v.Models),
		MonthlyBudget:             &monthly,
		BudgetMode:                v.BudgetMode,
		ThrottleRequestsPerMinute: v.ThrottleRequestsPerMinute,
		Expires:                   v.Expires.UTC(),
		RequestsPerMinute:         v.RequestsPerMinute,
		TokensPerMinute:           v.TokensPerMinute,
		RotationIntervalDays:      &interval,
	}
}

func decodeRevision(cm *corev1.ConfigMap) (Revision, error) {
	var r Revision
	if err := json.Unmarshal([]byte(cm.Data[revisionData]), &r); err != nil {
		return Revision{}, fmt.Errorf("keys: decode revision %s: %w", cm.Name, err)
	}

	r.Key = cm.Labels[LabelName]
	r.obj = cm

	return r, nil
}

func (s *Service) listRevisions(ctx context.Context, name string) ([]Revision, error) {
	out, _, err := s.readRevisions(ctx, name)

	return out, err
}

func (s *Service) readRevisions(ctx context.Context, name string) (revs []Revision, unreadable int, err error) {
	labels := client.MatchingLabels{LabelRevision: "true"}
	if name != "" {
		labels[LabelName] = name
	}

	var list corev1.ConfigMapList
	if err := s.r.List(ctx, &list, client.InNamespace(s.opts.Namespace), labels); err != nil {
		return nil, 0, fmt.Errorf("keys: list revisions: %w", err)
	}

	out := make([]Revision, 0, len(list.Items))

	for i := range list.Items {
		r, err := decodeRevision(&list.Items[i])
		if err != nil {
			unreadable++

			continue
		}

		out = append(out, r)
	}

	slices.SortFunc(out, func(a, b Revision) int {
		if c := strings.Compare(a.Key, b.Key); c != 0 {
			return c
		}

		return a.Number - b.Number
	})

	return out, unreadable, nil
}

func (s *Service) newRevision(actor identity.Actor, role ActorRole, name string, action Action, reason string) *Revision {
	return &Revision{
		Key:          name,
		Time:         s.opts.Now().UTC().Truncate(time.Second),
		Actor:        actor.Name,
		ActorSubject: actor.Subject,
		ActorIssuer:  actor.Issuer,
		ActorRole:    role,
		Action:       action,
		Result:       ResultPending,
		Reason:       reason,
	}
}

func (s *Service) writeRevision(ctx context.Context, r *Revision) error {
	existing, err := s.listRevisions(ctx, r.Key)
	if err != nil {
		return err
	}

	n := 1
	if len(existing) > 0 {
		n = existing[len(existing)-1].Number + 1
	}

	for range revisionAttempts {
		r.Number = n

		cm, err := s.revisionObject(r)
		if err != nil {
			return err
		}

		err = s.c.Create(ctx, cm)
		if err == nil {
			r.obj = cm

			return nil
		}

		if !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("keys: write revision: %w", err)
		}

		n++
	}

	return fmt.Errorf("keys: write revision of %s: no free number after %d attempts", r.Key, revisionAttempts)
}

func (s *Service) revisionObject(r *Revision) (*corev1.ConfigMap, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("keys: encode revision: %w", err)
	}

	return &corev1.ConfigMap{
		Name:      revisionName(r.Key, r.Number),
		Namespace: s.opts.Namespace,
		Labels: map[string]string{
			LabelRevision: "true",
			LabelName:     r.Key,
		},
		Data: map[string]string{revisionData: string(b)},
	}, nil
}

func (s *Service) finish(ctx context.Context, r *Revision, result Result, cause error) error {
	r.Result = result
	if cause != nil {
		r.Message = message(cause)
	}

	b, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("keys: encode revision: %w", err)
	}

	r.obj.Data = map[string]string{revisionData: string(b)}
	if err := s.c.Update(ctx, r.obj); err != nil {
		return fmt.Errorf("keys: complete revision %s: %w", r.obj.Name, err)
	}

	return nil
}

func message(err error) string {
	if v, ok := errors.AsType[*ValidationError](err); ok {
		return strings.Join(v.Problems, "; ")
	}

	if c, ok := errors.AsType[*ConflictError](err); ok {
		return c.Reason
	}

	return err.Error()
}

func (s *Service) refuse(ctx context.Context, r *Revision, cause error) error {
	r.Result = ResultRefused
	r.Message = message(cause)

	if err := s.recordRefusal(ctx, r); err != nil {
		return errors.Join(cause, fmt.Errorf("record refusal: %w", err))
	}

	return cause
}

func (s *Service) recordRefusal(ctx context.Context, r *Revision) error {
	for range revisionAttempts {
		own, err := s.listRevisions(ctx, r.Key)
		if err != nil {
			return err
		}

		if p, ok := r.repeatOf(own); ok {
			err := s.addRefusal(ctx, p, r.Time)
			if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
				continue
			}

			return err
		}

		all, err := s.listRevisions(ctx, "")
		if err != nil {
			return err
		}

		if r.recentRefusals(all) >= refusalsPerActor {
			return ErrRefusalNotRecorded
		}

		return s.writeRevision(ctx, r)
	}

	return fmt.Errorf("keys: record refusal of %s: the revision kept changing", r.Key)
}

func (r *Revision) repeatOf(own []Revision) (Revision, bool) {
	for _, p := range slices.Backward(own) {
		if r.repeats(p) {
			return p, true
		}
	}

	return Revision{}, false
}

func (r *Revision) repeats(p Revision) bool {
	return p.Result == ResultRefused && p.Key == r.Key && p.Action == r.Action && p.Message == r.Message &&
		r.sameActor(p) && p.ActorRole == r.ActorRole && r.follows(p)
}

func (r *Revision) recentRefusals(revs []Revision) int {
	n := 0

	for _, p := range revs {
		if p.Result == ResultRefused && r.sameActor(p) && r.follows(p) {
			n++
		}
	}

	return n
}

func (r *Revision) follows(p Revision) bool {
	d := r.Time.Sub(p.Time)

	return d >= 0 && d < refusalWindow
}

func (r *Revision) sameActor(o Revision) bool {
	if r.ActorSubject != "" || o.ActorSubject != "" {
		return r.ActorSubject == o.ActorSubject && r.ActorIssuer == o.ActorIssuer
	}

	return r.Actor == o.Actor
}

func (s *Service) addRefusal(ctx context.Context, p Revision, at time.Time) error {
	p.Count = max(p.Count, 1) + 1
	p.LastTime = at

	return s.rewrite(ctx, p)
}

func (s *Service) rewrite(ctx context.Context, r Revision) error {
	b, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("keys: encode revision: %w", err)
	}

	obj := r.obj.DeepCopy()
	obj.Data = map[string]string{revisionData: string(b)}

	if err := s.c.Update(ctx, obj); err != nil {
		return fmt.Errorf("keys: rewrite revision %s: %w", obj.Name, err)
	}

	return nil
}

func (s *Service) fail(ctx context.Context, r *Revision, result Result, cause error) error {
	if err := s.finish(ctx, r, result, cause); err != nil {
		return errors.Join(cause, err)
	}

	return cause
}

// AuditFilter selects revisions. Empty fields match everything; Month is "YYYY-MM", Key matches
// part of a key name, and Action "refused" and "failed" also match the result.
type AuditFilter struct {
	Month  string
	Action string
	Actor  string
	Key    string
}

// Audit returns the revisions the filter selects, newest first.
func (s *Service) Audit(ctx context.Context, f AuditFilter) ([]Revision, error) {
	all, err := s.listRevisions(ctx, "")
	if err != nil {
		return nil, err
	}

	out := make([]Revision, 0, len(all))

	for _, r := range all {
		if f.matches(r) {
			out = append(out, r)
		}
	}

	slices.SortStableFunc(out, func(a, b Revision) int {
		if c := b.Time.Compare(a.Time); c != 0 {
			return c
		}

		return b.Number - a.Number
	})

	return out, nil
}

func (f AuditFilter) matches(r Revision) bool {
	if f.Month != "" && r.Time.UTC().Format("2006-01") != f.Month {
		return false
	}

	if !strings.Contains(r.Key, f.Key) {
		return false
	}

	if f.Actor != "" && r.Actor != f.Actor {
		return false
	}

	if f.Action != "" && string(r.Action) != f.Action && string(r.Result) != f.Action {
		return false
	}

	return true
}

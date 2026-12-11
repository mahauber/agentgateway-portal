package keys

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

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

// State is what a revision records about a key before or after its action.
type State struct {
	Purpose           string            `json:"purpose,omitempty"`
	CostCenter        string            `json:"cost_center,omitempty"`
	Models            []string          `json:"models,omitempty"`
	MonthlyBudget     *money.Units      `json:"monthly_budget,omitempty"`
	Expires           time.Time         `json:"expires,omitzero"`
	RequestsPerMinute int64             `json:"requests_per_minute,omitempty"`
	TokensPerMinute   int64             `json:"tokens_per_minute,omitempty"`
	Generations       []GenerationState `json:"generations,omitempty"`
}

// GenerationState is a generation as a revision records it.
type GenerationState struct {
	Generation int       `json:"generation"`
	Expires    time.Time `json:"expires"`
}

// Change is the state of a key before and after the action of a revision, and why a refused or
// failed action did not happen.
type Change struct {
	Before *State `json:"before,omitempty"`
	After  *State `json:"after,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Revision is one write action on a key, stored as the ConfigMap vk-<name>.v<N>.
type Revision struct {
	Key    string    `json:"-"`
	Number int       `json:"revision"`
	Time   time.Time `json:"time"`
	Actor  string    `json:"actor"`
	Action Action    `json:"action"`
	Result Result    `json:"result"`
	Change Change    `json:"change"`
	Reason string    `json:"reason"`

	obj *corev1.ConfigMap
}

const (
	revisionData     = "revision.json"
	revisionAttempts = 20
)

func revisionName(name string, n int) string {
	return fmt.Sprintf("vk-%s.v%d", name, n)
}

func stateOf(v Settings) *State {
	budget := v.MonthlyBudget

	return &State{
		Purpose:           v.Purpose,
		CostCenter:        v.CostCenter,
		Models:            slices.Clone(v.Models),
		MonthlyBudget:     &budget,
		Expires:           v.Expires.UTC(),
		RequestsPerMinute: v.RequestsPerMinute,
		TokensPerMinute:   v.TokensPerMinute,
	}
}

func generationStates(gens []Generation) []GenerationState {
	out := make([]GenerationState, 0, len(gens))
	for _, g := range gens {
		out = append(out, GenerationState{Generation: g.Number, Expires: g.Expires.UTC()})
	}

	return out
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
	labels := client.MatchingLabels{LabelRevision: "true"}
	if name != "" {
		labels[LabelName] = name
	}

	var list corev1.ConfigMapList
	if err := s.r.List(ctx, &list, client.InNamespace(s.opts.Namespace), labels); err != nil {
		return nil, fmt.Errorf("keys: list revisions: %w", err)
	}

	out := make([]Revision, 0, len(list.Items))

	for i := range list.Items {
		r, err := decodeRevision(&list.Items[i])
		if err != nil {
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

	return out, nil
}

func (s *Service) newRevision(actor, name string, action Action, reason string) *Revision {
	return &Revision{
		Key:    name,
		Time:   s.opts.Now().UTC().Truncate(time.Second),
		Actor:  actor,
		Action: action,
		Result: ResultPending,
		Reason: reason,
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
		r.Change.Error = cause.Error()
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

func (s *Service) refuse(ctx context.Context, r *Revision, cause error) error {
	r.Result = ResultRefused
	r.Change.Error = cause.Error()

	if err := s.writeRevision(ctx, r); err != nil {
		return errors.Join(cause, fmt.Errorf("record refusal: %w", err))
	}

	return cause
}

func (s *Service) fail(ctx context.Context, r *Revision, result Result, cause error) error {
	if err := s.finish(ctx, r, result, cause); err != nil {
		return errors.Join(cause, err)
	}

	return cause
}

// AuditFilter selects revisions. Empty fields match everything; Month is "YYYY-MM". Action
// "refused" and "failed" match the result.
type AuditFilter struct {
	Month  string
	Action string
	Actor  string
	Key    string
}

// Audit returns the revisions the filter selects, newest first.
func (s *Service) Audit(ctx context.Context, f AuditFilter) ([]Revision, error) {
	if f.Key != "" && !ValidName(f.Key) {
		return nil, nil
	}

	all, err := s.listRevisions(ctx, f.Key)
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

	if f.Actor != "" && r.Actor != f.Actor {
		return false
	}

	if f.Action != "" && string(r.Action) != f.Action && string(r.Result) != f.Action {
		return false
	}

	return true
}

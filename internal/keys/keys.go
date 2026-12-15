// Package keys manages the virtual keys of agentgateway as labelled Secrets and records every
// write action as a revision ConfigMap beside them (ADR-001).
package keys

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

// Labels and annotations of key Secrets and revision ConfigMaps.
const (
	LabelName       = "agentgateway-portal.dev/name"
	LabelGeneration = "agentgateway-portal.dev/generation"
	LabelRevision   = "agentgateway-portal.dev/revision"
	LabelManagedBy  = "app.kubernetes.io/managed-by"
	ManagedByValue  = "agentgateway-portal"

	AnnotationPurpose   = "agentgateway-portal.dev/purpose"
	AnnotationCreatedBy = "agentgateway-portal.dev/created-by"
	AnnotationCreatedAt = "agentgateway-portal.dev/created-at"
	AnnotationReason    = "agentgateway-portal.dev/reason"

	AnnotationRotationInterval = "agentgateway-portal.dev/rotation-interval-days"

	DefaultSelectorKey   = "agentgateway-portal.dev/key"
	DefaultSelectorValue = "true"

	// SystemActor is the actor of the revisions the cleanup loop writes.
	SystemActor = "system"
)

// Errors that the service returns; test them with errors.Is.
var (
	ErrNotFound             = errors.New("keys: not found")
	ErrConflict             = errors.New("keys: conflict")
	ErrForeign              = errors.New("keys: key is not managed by the portal")
	ErrPreconditionRequired = errors.New("keys: resource version required")
	ErrNameTaken            = errors.New("keys: name is taken")
	ErrRefusalNotRecorded   = errors.New("keys: refusal not recorded: the actor has too many refused revisions")
)

// ConflictError is a refusal because of another write or a taken name; it matches ErrConflict,
// and ErrNameTaken when NameTaken is set.
type ConflictError struct {
	Reason    string
	NameTaken bool
}

// Error names the conflict.
func (e *ConflictError) Error() string {
	return "keys: conflict: " + e.Reason
}

// Is reports whether target is ErrConflict, or ErrNameTaken for a taken name.
func (e *ConflictError) Is(target error) bool {
	return target == ErrConflict || (e.NameTaken && target == ErrNameTaken)
}

// ValidationError lists what is wrong with a request.
type ValidationError struct {
	Problems []string
}

// Error lists the problems.
func (e *ValidationError) Error() string {
	return fmt.Sprintf("keys: invalid request: %v", e.Problems)
}

// Options configures the service. Zero fields take their defaults, except Namespace, which must
// be set. A MaxMonthlyBudget of zero sets no upper limit on a key's monthly budget. BudgetModes are
// the modes a new key or an edit may choose; a key keeps a mode that is no longer offered until an
// edit changes it. RotationIntervals are the intervals, in whole days, a new key or an edit may
// choose for scheduled rotation; a key keeps one that is no longer offered until an edit changes
// it. WriteTimeout
// bounds a write action from its first write on; the action no longer follows the caller's
// cancellation from there.
type Options struct {
	Namespace            string
	SelectorKey          string
	SelectorValue        string
	MaxLifetime          time.Duration
	MaxMonthlyBudget     money.Units
	RotationOverlaps     []time.Duration
	RotationIntervals    []time.Duration
	BudgetModes          []budget.Mode
	RemoveAfter          time.Duration
	AuditRetentionMonths int
	UnitsPerEuro         int64
	CleanupInterval      time.Duration
	WriteTimeout         time.Duration
	Now                  func() time.Time
}

const day = 24 * time.Hour

func orDefault[T comparable](v *T, fallback T) {
	var zero T
	if *v == zero {
		*v = fallback
	}
}

func (o Options) withDefaults() (Options, error) {
	if o.SelectorKey == "" {
		o.SelectorKey, o.SelectorValue = DefaultSelectorKey, DefaultSelectorValue
	}

	if o.RotationOverlaps == nil {
		o.RotationOverlaps = []time.Duration{0, day, 7 * day, 14 * day}
	}

	if o.RotationIntervals == nil {
		o.RotationIntervals = []time.Duration{30 * day, 90 * day, 180 * day}
	}

	if o.BudgetModes == nil {
		o.BudgetModes = []budget.Mode{budget.Hard}
	}

	if o.Now == nil {
		o.Now = time.Now
	}

	orDefault(&o.MaxLifetime, 8760*time.Hour)
	orDefault(&o.RemoveAfter, 720*time.Hour)
	orDefault(&o.AuditRetentionMonths, 13)
	orDefault(&o.UnitsPerEuro, int64(money.PerEuro))
	orDefault(&o.CleanupInterval, time.Minute)
	orDefault(&o.WriteTimeout, 30*time.Second)

	return o, o.validate()
}

func (o Options) validateRotation() []error {
	var errs []error

	if slices.ContainsFunc(o.RotationOverlaps, func(d time.Duration) bool { return d < 0 }) {
		errs = append(errs, errors.New("rotation overlaps must not be negative"))
	}

	if slices.ContainsFunc(o.RotationIntervals, func(d time.Duration) bool { return d < day || d%day != 0 }) {
		errs = append(errs, errors.New("rotation intervals must be whole days"))
	}

	return errs
}

func (o Options) validate() error {
	var errs []error

	if o.Namespace == "" {
		errs = append(errs, errors.New("namespace is required"))
	}

	if o.SelectorValue == "" {
		errs = append(errs, errors.New("selector value is required"))
	}

	if o.MaxMonthlyBudget < 0 || o.MaxLifetime < 0 || o.RemoveAfter < 0 || o.AuditRetentionMonths < 0 || o.UnitsPerEuro < 0 || o.CleanupInterval < 0 || o.WriteTimeout < 0 {
		errs = append(errs, errors.New("limits must not be negative"))
	}

	errs = append(errs, o.validateRotation()...)

	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("keys: options: %w", err)
	}

	return nil
}

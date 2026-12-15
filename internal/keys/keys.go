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
	"github.com/mahauber/agentgateway-portal/internal/usage"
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
	AnnotationOwner     = "agentgateway-portal.dev/owner"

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
// edit changes it. MetadataNames are the names a key's metadata may use, an allow list of
// usage.ValidMetadataName; a key keeps a pair whose name is no longer listed until an edit changes
// it. WriteTimeout bounds a write action from its first write on; the action no longer follows the
// caller's cancellation from there.
type Options struct {
	Namespace            string
	SelectorKey          string
	SelectorValue        string
	MaxLifetime          time.Duration
	MaxMonthlyBudget     money.Units
	RotationOverlaps     []time.Duration
	BudgetModes          []budget.Mode
	MetadataNames        []string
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

	if slices.ContainsFunc(o.RotationOverlaps, func(d time.Duration) bool { return d < 0 }) {
		errs = append(errs, errors.New("rotation overlaps must not be negative"))
	}

	if err := CheckMetadataNames(o.MetadataNames); err != nil {
		errs = append(errs, err)
	}

	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("keys: options: %w", err)
	}

	return nil
}

// CheckMetadataNames reports what is wrong with an allow list of metadata names: each must pass
// usage.ValidMetadataName, appear once, and the list must hold at most usage.MaxMetadataNames.
func CheckMetadataNames(names []string) error {
	var errs []error

	if len(names) > usage.MaxMetadataNames {
		errs = append(errs, fmt.Errorf("at most %d metadata names are allowed", usage.MaxMetadataNames))
	}

	for i, n := range names {
		if !usage.ValidMetadataName(n) {
			errs = append(errs, fmt.Errorf("metadata name %q must be 1 to 32 characters of a-z, 0-9 and _, start with a letter, and not be caller, caller_kind, client, cost_center, gateway or unpriced", n))
		}

		if slices.Contains(names[:i], n) {
			errs = append(errs, fmt.Errorf("metadata name %q is listed twice", n))
		}
	}

	return errors.Join(errs...)
}

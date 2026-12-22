package budgets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

// AmountsFile is the key of the amounts in the ConfigMaps of amounts and defaults.
const AmountsFile = "amounts.yaml"

// The labels and annotations of the portal's ConfigMaps.
const (
	ManagedByLabel     = "app.kubernetes.io/managed-by"
	ManagedByPortal    = "agentgateway-portal"
	AmountsLabel       = "agentgateway-portal.dev/budget-amounts"
	ChecksumAnnotation = "agentgateway-portal.dev/checksum"
)

// MaxAmountsBytes is the largest amounts file the portal writes.
const MaxAmountsBytes = ratelimit.MaxFileBytes

// The errors of Set.
var (
	ErrChanged    = errors.New("the amount was changed meanwhile")
	ErrHandEdited = errors.New("the amounts were changed outside the portal and are being taken over; try again in a few seconds")
	ErrReadOnly   = errors.New("amounts are set in Git only (budgets.portalManaged is false)")
)

// InvalidError is a change the portal refuses to write.
type InvalidError struct{ Err error }

func (e *InvalidError) Error() string { return e.Err.Error() }

func (e *InvalidError) Unwrap() error { return e.Err }

// RateLimit names the rendered configuration's ConfigMap and the rate limit service's address,
// empty for the address of the policies' backendRef.
type RateLimit struct {
	Namespace string
	Name      string
	Address   string
}

// Settings are a gateway's budget settings.
type Settings struct {
	Gateway string
	// Namespace holds the ConfigMaps of the amounts and of the defaults.
	Namespace string
	// PortalManaged lets admins set amounts in the portal; false leaves the defaults from Git only.
	PortalManaged bool
	Policies      []PolicyRef
	Entries       map[string]Mapping
	RateLimit     RateLimit
	// UnitsPerCurrencyUnit is the number of budget units in one unit of the currency, the factor
	// of the gateway's cost expression.
	UnitsPerCurrencyUnit int64
	// Alerts are the alert settings by dimension ID; a dimension without one alerts to the admin
	// channel at the default thresholds.
	Alerts map[string]Alerting
	// KeyPolicy is the gateway's key policy, whose budget descriptor a raise of a key sends.
	KeyPolicy PolicyRef
	// PersonClaim is the dotted path of the token claim that names a person, which the entry of
	// the person must read; sub when empty.
	PersonClaim string
}

// AmountsName is the name of the ConfigMap of the amounts set in the portal.
func (s Settings) AmountsName() string { return "budget-amounts-" + s.Gateway }

// DefaultsName is the name of the ConfigMap of the defaults from the chart's values.
func (s Settings) DefaultsName() string { return "budget-defaults-" + s.Gateway }

// State is what the ConfigMaps of amounts and defaults hold.
type State struct {
	Portal   []Amount
	Defaults []Amount
	// Exists reports that the ConfigMap of the amounts exists.
	Exists bool
	// HandEdited reports that the amounts were written outside the portal: their checksum is not
	// the one the portal recorded, or their ConfigMap is gone.
	HandEdited bool
	// Invalid says what is wrong with the amounts, nil when nothing is.
	Invalid error
	// DefaultsInvalid says what is wrong with the defaults, nil when nothing is.
	DefaultsInvalid error
	version         string
}

// Store reads and writes the amounts of one gateway in its ConfigMaps.
type Store struct {
	settings Settings
	r        client.Reader
	w        client.Writer
}

// NewStore returns the store of s's gateway, reading through r, which must not be a cache, and
// writing through w.
func NewStore(s Settings, r client.Reader, w client.Writer) *Store {
	return &Store{settings: s, r: r, w: w}
}

// Load reads the amounts and the defaults.
func (s *Store) Load(ctx context.Context) (State, error) {
	var st State

	amounts, err := s.get(ctx, s.settings.AmountsName())
	if err != nil {
		return State{}, err
	}

	st.HandEdited = amounts == nil

	if amounts != nil {
		st.Exists, st.version = true, amounts.ResourceVersion
		data := amounts.Data[AmountsFile]
		st.HandEdited = amounts.Annotations[ChecksumAnnotation] != checksum(data)
		st.Portal, st.Invalid = parse(data)
	}

	defaults, err := s.get(ctx, s.settings.DefaultsName())
	if err != nil {
		return State{}, err
	}

	if defaults != nil {
		st.Defaults, st.DefaultsInvalid = parse(defaults.Data[AmountsFile])
	}

	return st, nil
}

func (s *Store) get(ctx context.Context, name string) (*corev1.ConfigMap, error) {
	var cm corev1.ConfigMap

	err := s.r.Get(ctx, client.ObjectKey{Namespace: s.settings.Namespace, Name: name}, &cm)

	switch {
	case apierrors.IsNotFound(err):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("budgets: get ConfigMap %s/%s: %w", s.settings.Namespace, name, err)
	}

	return &cm, nil
}

func parse(data string) ([]Amount, error) {
	list := []Amount{}
	if strings.TrimSpace(data) == "" {
		return list, nil
	}

	if err := yaml.UnmarshalStrict([]byte(data), &list); err != nil {
		return nil, fmt.Errorf("%s does not hold a list of amounts: %w", AmountsFile, err)
	}

	for i := range list {
		if list[i].Values == nil {
			list[i].Values = []string{}
		}
	}

	if err := CheckAmounts(list); err != nil {
		return nil, err
	}

	return list, nil
}

func checksum(data string) string {
	sum := sha256.Sum256([]byte(data))

	return hex.EncodeToString(sum[:])
}

// Change sets or removes the amount of one budget. Units nil removes it. Seen is what the admin saw
// before the change, nil for no amount; a different amount now refuses the change with ErrChanged.
type Change struct {
	Descriptor []string
	Values     []string
	Units      *int64
	Seen       *int64
}

const attempts = 5

// Set applies c to the amounts and returns the amount it replaced, nil for none. A write that
// collides with a change of another amount is tried again.
func (s *Store) Set(ctx context.Context, c Change) (*int64, error) {
	if !s.settings.PortalManaged {
		return nil, ErrReadOnly
	}

	for range attempts {
		prev, err := s.set(ctx, c)
		if !apierrors.IsConflict(err) && !apierrors.IsAlreadyExists(err) {
			return prev, err
		}
	}

	return nil, ErrChanged
}

func (s *Store) set(ctx context.Context, c Change) (*int64, error) {
	cm, err := s.get(ctx, s.settings.AmountsName())
	if err != nil {
		return nil, err
	}

	list := []Amount{}

	if cm != nil {
		data := cm.Data[AmountsFile]
		if cm.Annotations[ChecksumAnnotation] != checksum(data) {
			return nil, ErrHandEdited
		}

		if list, err = parse(data); err != nil {
			return nil, &InvalidError{Err: fmt.Errorf("the amounts cannot be read: %w", err)}
		}
	}

	key := Key(c.Descriptor, c.Values)
	i := slices.IndexFunc(list, func(a Amount) bool { return a.Key() == key })

	var prev *int64
	if i >= 0 {
		prev = new(list[i].Units)
	}

	if !sameUnits(prev, c.Seen) {
		return nil, ErrChanged
	}

	switch {
	case c.Units == nil && i >= 0:
		list = slices.Delete(list, i, i+1)
	case c.Units != nil && i >= 0:
		list[i].Units = *c.Units
	case c.Units != nil:
		list = append(list, Amount{Descriptor: c.Descriptor, Values: nonNil(c.Values), Units: *c.Units})
	}

	data, err := encodeAmounts(list)
	if err != nil {
		return nil, err
	}

	return prev, s.write(ctx, cm, data)
}

func sameUnits(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}

	return *a == *b
}

func encodeAmounts(list []Amount) (string, error) {
	if err := CheckAmounts(list); err != nil {
		return "", &InvalidError{Err: err}
	}

	sorted := slices.Clone(list)
	slices.SortFunc(sorted, func(a, b Amount) int { return strings.Compare(a.Key(), b.Key()) })

	b, err := yaml.Marshal(sorted)
	if err != nil {
		return "", fmt.Errorf("budgets: encode amounts: %w", err)
	}

	if len(b) > MaxAmountsBytes {
		return "", &InvalidError{Err: fmt.Errorf("the amounts would hold %d bytes, more than %d: remove amounts that the defaults cover", len(b), MaxAmountsBytes)}
	}

	return string(b), nil
}

func (s *Store) write(ctx context.Context, cm *corev1.ConfigMap, data string) error {
	labels := map[string]string{ManagedByLabel: ManagedByPortal, AmountsLabel: "true"}

	if cm == nil {
		cm = &corev1.ConfigMap{
			Namespace: s.settings.Namespace, Name: s.settings.AmountsName(), Labels: labels,
			Annotations: map[string]string{ChecksumAnnotation: checksum(data)},
			Data:        map[string]string{AmountsFile: data},
		}

		if err := s.w.Create(ctx, cm); err != nil {
			return fmt.Errorf("budgets: create the amounts: %w", err)
		}

		return nil
	}

	if cm.Labels == nil {
		cm.Labels = map[string]string{}
	}

	if cm.Annotations == nil {
		cm.Annotations = map[string]string{}
	}

	maps.Copy(cm.Labels, labels)

	cm.Annotations[ChecksumAnnotation] = checksum(data)
	cm.Data = map[string]string{AmountsFile: data}
	cm.BinaryData = nil

	if err := s.w.Update(ctx, cm); err != nil {
		return fmt.Errorf("budgets: update the amounts: %w", err)
	}

	return nil
}

// Adopt records the amounts of st, which were written outside the portal, as the portal's own: it
// sets the checksum, or creates an empty ConfigMap when it is gone. It fails with a conflict when
// the amounts changed since st was read.
func (s *Store) Adopt(ctx context.Context, st State) error {
	if st.Invalid != nil {
		return st.Invalid
	}

	data, err := encodeAmounts(st.Portal)
	if err != nil {
		return err
	}

	var cm *corev1.ConfigMap

	if st.Exists {
		cm, err = s.get(ctx, s.settings.AmountsName())
		if err != nil {
			return err
		}

		if cm == nil || cm.ResourceVersion != st.version {
			return apierrors.NewConflict(corev1.Resource("configmaps"), s.settings.AmountsName(), errors.New("changed meanwhile"))
		}
	}

	return s.write(ctx, cm, data)
}

// Reader returns the reader the store reads its ConfigMaps through.
func (s *Store) Reader() client.Reader { return s.r }

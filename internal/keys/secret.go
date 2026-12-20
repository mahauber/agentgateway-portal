package keys

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/identity"
)

// Metadata is the metadata of a key entry as the gateway reads it (apiKey.*).
type Metadata struct {
	Name               string    `json:"name"`
	Models             []string  `json:"models"`
	Issued             time.Time `json:"issued"`
	Expires            time.Time `json:"expires"`
	CostCenter         string    `json:"cost_center,omitempty"`
	MonthlyBudgetUnits int64     `json:"monthly_budget_units"`
	RequestsPerMinute  int64     `json:"requests_per_minute,omitempty"`
	TokensPerMinute    int64     `json:"tokens_per_minute,omitempty"`
	// BudgetMode is empty for budget.Hard.
	BudgetMode                string `json:"budget_mode,omitempty"`
	ThrottleRequestsPerMinute int64  `json:"throttle_requests_per_minute,omitempty"`
	// Tags is the key's metadata, which the gateway's access log passes on to the journal
	// (apiKey.tags["<name>"]); omitted when the key has none.
	Tags map[string]string `json:"tags,omitempty"`
}

type entry struct {
	KeyHash  string   `json:"keyHash"`
	Metadata Metadata `json:"metadata"`
}

// Key is a virtual key with all its generations.
type Key struct {
	Settings

	Name            string
	Managed         bool
	Issued          time.Time
	CreatedBy       string
	CreatedAt       time.Time
	Generations     []Generation
	ResourceVersion string
	// Ended is ActionRevoked or ActionRemoved for a key that has no Secret any more and empty for
	// a key that has one; EndedAt is the time of the revision that revoked or removed it, zero
	// when none did.
	Ended   Action
	EndedAt time.Time
	// OwnerAmbiguous reports that the cleanup loop found sign-ins of two or more people with the
	// e-mail address of the key's person owner and bound none, and that the owner has not been
	// edited since. Only Get and MarkAmbiguousOwners set it.
	OwnerAmbiguous bool
}

// Generation is one Secret of a key.
type Generation struct {
	Number  int
	Expires time.Time
	Secret  string
}

// Newest returns the generation with the highest number.
func (k Key) Newest() Generation {
	if len(k.Generations) == 0 {
		return Generation{}
	}

	return k.Generations[len(k.Generations)-1]
}

type generation struct {
	obj    *corev1.Secret
	number int
	meta   Metadata
	hash   string
}

func secretName(name string, gen int) string {
	return fmt.Sprintf("vk-%s-%d", name, gen)
}

func encodeEntry(hash string, meta Metadata) ([]byte, error) {
	meta.Issued = meta.Issued.UTC().Truncate(time.Second)
	meta.Expires = meta.Expires.UTC().Truncate(time.Second)

	b, err := json.Marshal(entry{KeyHash: hash, Metadata: meta})
	if err != nil {
		return nil, fmt.Errorf("keys: encode entry: %w", err)
	}

	return b, nil
}

func decodeEntry(b []byte) (entry, error) {
	var e entry
	if err := json.Unmarshal(b, &e); err != nil {
		return entry{}, fmt.Errorf("keys: decode entry: %w", err)
	}

	return e, nil
}

func (s *Service) newSecret(name string, gen int, hash string, meta Metadata, ann map[string]string) (*corev1.Secret, error) {
	data, err := encodeEntry(hash, meta)
	if err != nil {
		return nil, err
	}

	annotations := map[string]string{}

	for k, v := range ann {
		if v != "" {
			annotations[k] = v
		}
	}

	return &corev1.Secret{
		Name:      secretName(name, gen),
		Namespace: s.opts.Namespace,
		Labels: map[string]string{
			s.opts.SelectorKey: s.opts.SelectorValue,
			LabelName:          name,
			LabelGeneration:    strconv.Itoa(gen),
			LabelManagedBy:     ManagedByValue,
		},
		Annotations: annotations,
		Type:        corev1.SecretTypeOpaque,
		Data:        map[string][]byte{name: data},
	}, nil
}

func setEntry(obj *corev1.Secret, name, hash string, meta Metadata) error {
	data, err := encodeEntry(hash, meta)
	if err != nil {
		return err
	}

	obj.Data = map[string][]byte{name: data}

	return nil
}

func isManaged(obj *corev1.Secret) bool {
	return obj.Labels[LabelManagedBy] == ManagedByValue
}

func parseManaged(obj *corev1.Secret) (generation, error) {
	name := obj.Labels[LabelName]
	if !ValidName(name) {
		return generation{}, errors.New("keys: secret without a valid name label")
	}

	n, err := strconv.Atoi(obj.Labels[LabelGeneration])
	if err != nil || n < 1 || obj.Name != secretName(name, n) {
		return generation{}, errors.New("keys: secret without a valid generation label")
	}

	if len(obj.Data) != 1 {
		return generation{}, errors.New("keys: secret must hold exactly one entry")
	}

	e, err := decodeEntry(obj.Data[name])
	if err != nil {
		return generation{}, err
	}

	if e.Metadata.Name != name || !strings.HasPrefix(e.KeyHash, "sha256:") {
		return generation{}, errors.New("keys: entry does not belong to its secret")
	}

	return generation{obj: obj, number: n, meta: e.Metadata, hash: e.KeyHash}, nil
}

func (s *Service) managedKey(gens []generation) Key {
	slices.SortFunc(gens, func(a, b generation) int { return a.number - b.number })

	newest := gens[len(gens)-1]
	k := s.keyFromMeta(newest.meta, newest.obj)
	k.Managed = true
	k.ResourceVersion = newest.obj.ResourceVersion

	for _, g := range gens {
		k.Generations = append(k.Generations, Generation{Number: g.number, Expires: g.meta.Expires, Secret: g.obj.Name})
	}

	return k
}

func (s *Service) keyFromMeta(m Metadata, obj *corev1.Secret) Key {
	k := Key{
		Name:                      m.Name,
		Purpose:                   obj.Annotations[AnnotationPurpose],
		CostCenter:                m.CostCenter,
		Models:                    m.Models,
		MonthlyBudget:             s.budgetMoney(m.MonthlyBudgetUnits),
		Expires:                   m.Expires,
		RequestsPerMinute:         m.RequestsPerMinute,
		TokensPerMinute:           m.TokensPerMinute,
		Issued:                    m.Issued,
		BudgetMode:                budget.Mode(m.BudgetMode),
		ThrottleRequestsPerMinute: m.ThrottleRequestsPerMinute,
		Metadata:                  maps.Clone(m.Tags),
		Owner:                     decodeOwner(obj.Annotations[AnnotationOwner]),
		Alerts:                    decodeAlerts(obj.Annotations[AnnotationAlerts]),
		CreatedBy:                 obj.Annotations[AnnotationCreatedBy],
		RotationInterval:          parseInterval(obj.Annotations[AnnotationRotationInterval]),
	}

	if k.BudgetMode == "" {
		k.BudgetMode = budget.Hard
	}

	if t, err := time.Parse(time.RFC3339, obj.Annotations[AnnotationCreatedAt]); err == nil {
		k.CreatedAt = t
	}

	return k
}

func (s *Service) foreignKeys(obj *corev1.Secret) []Key {
	ids := make([]string, 0, len(obj.Data))
	for id := range obj.Data {
		ids = append(ids, id)
	}

	slices.Sort(ids)

	out := make([]Key, 0, len(ids))

	for _, id := range ids {
		e, err := decodeEntry(obj.Data[id])
		if err != nil {
			e = entry{}
		}

		if e.Metadata.Name == "" {
			e.Metadata.Name = id
		}

		k := s.keyFromMeta(e.Metadata, obj)
		k.Generations = []Generation{{Expires: e.Metadata.Expires, Secret: obj.Name}}
		k.ResourceVersion = obj.ResourceVersion
		out = append(out, k)
	}

	return out
}

func preconditions(obj *corev1.Secret) client.Preconditions {
	uid, rv := obj.UID, obj.ResourceVersion

	return client.Preconditions{UID: &uid, ResourceVersion: &rv}
}

func encodeOwner(o identity.Contact) string {
	if o.IsZero() {
		return ""
	}

	b, err := json.Marshal(o)
	if err != nil {
		return ""
	}

	return string(b)
}

func decodeOwner(s string) identity.Contact {
	var o identity.Contact
	if s == "" || json.Unmarshal([]byte(s), &o) != nil {
		return identity.Contact{}
	}

	return o
}

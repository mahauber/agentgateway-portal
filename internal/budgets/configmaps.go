package budgets

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ConfigFile is the key of the rendered rate limit configuration in its ConfigMap.
const ConfigFile = "config.yaml"

// StatusAnnotation holds the Status on the ConfigMap of the rendered configuration.
const StatusAnnotation = "agentgateway-portal.dev/status"

// Status is what the leader last did with the gateway's budgets: when it rendered, what kept it
// from rendering, and which amounts the rate limit service answers with.
type Status struct {
	RenderedAt time.Time `json:"rendered_at,omitzero"`
	// Error says what keeps the portal from rendering the configuration, empty when nothing does.
	Error string `json:"error,omitempty"`
	// Entries hold, by the key of each rendered amount, whether the service confirmed it.
	Entries map[string]EntryStatus `json:"entries,omitempty"`
}

// EntryStatus is the confirmation of one rendered amount: the units it was rendered with, since
// when they are rendered, when every replica of the service first answered them, and since when a
// confirmed amount has not been answered again.
type EntryStatus struct {
	Units            int64     `json:"units"`
	Since            time.Time `json:"since"`
	ConfirmedAt      time.Time `json:"confirmed_at,omitzero"`
	UnconfirmedSince time.Time `json:"unconfirmed_since,omitzero"`
	Message          string    `json:"message,omitempty"`
	Detail           string    `json:"detail,omitempty"`
}

// ReadRendered returns the rendered configuration and the status on its ConfigMap; nil data when
// the ConfigMap does not exist.
func ReadRendered(ctx context.Context, r client.Reader, rl RateLimit) ([]byte, Status, error) {
	var cm corev1.ConfigMap

	err := r.Get(ctx, client.ObjectKey{Namespace: rl.Namespace, Name: rl.Name}, &cm)

	switch {
	case apierrors.IsNotFound(err):
		return nil, Status{}, nil
	case err != nil:
		return nil, Status{}, fmt.Errorf("budgets: get ConfigMap %s/%s: %w", rl.Namespace, rl.Name, err)
	}

	var st Status
	if s := cm.Annotations[StatusAnnotation]; s != "" {
		_ = json.Unmarshal([]byte(s), &st)
	}

	return []byte(cm.Data[ConfigFile]), st, nil
}

// UnsetDomain is the domain of the configuration the portal writes while it knows no domain of
// the policies: a valid file of no descriptors that the rate limit service loads beside the others.
const UnsetDomain = "agentgateway-portal-unset"

// WriteRendered makes the ConfigMap of rl hold data and status: it creates the ConfigMap when
// missing and sets back what anyone changed. Nil data leaves what the ConfigMap holds, and creates
// a missing one with fallback, which must be a configuration the service takes. It reads through
// r, which must not be a cache, and writes through w; a ConfigMap changed in between fails the
// write with a conflict. It reports whether the data changed.
func WriteRendered(ctx context.Context, r client.Reader, w client.Writer, rl RateLimit, data, fallback []byte, status Status) (bool, error) {
	ann, err := json.Marshal(status)
	if err != nil {
		return false, fmt.Errorf("budgets: encode status: %w", err)
	}

	var cm corev1.ConfigMap

	err = r.Get(ctx, client.ObjectKey{Namespace: rl.Namespace, Name: rl.Name}, &cm)

	switch {
	case apierrors.IsNotFound(err):
		if data == nil {
			data = fallback
		}

		cm = corev1.ConfigMap{
			Namespace: rl.Namespace, Name: rl.Name, Labels: renderedLabels(),
			Annotations: map[string]string{StatusAnnotation: string(ann)},
			Data:        map[string]string{ConfigFile: string(data)},
		}
		if err := w.Create(ctx, &cm); err != nil {
			return false, fmt.Errorf("budgets: create ConfigMap %s/%s: %w", rl.Namespace, rl.Name, err)
		}

		return true, nil
	case err != nil:
		return false, fmt.Errorf("budgets: get ConfigMap %s/%s: %w", rl.Namespace, rl.Name, err)
	}

	if data == nil {
		data = []byte(cm.Data[ConfigFile])
	}

	changed := !current(&cm, data)
	if !changed && cm.Annotations[StatusAnnotation] == string(ann) {
		return false, nil
	}

	if cm.Labels == nil {
		cm.Labels = map[string]string{}
	}

	maps.Copy(cm.Labels, renderedLabels())

	if cm.Annotations == nil {
		cm.Annotations = map[string]string{}
	}

	cm.Annotations[StatusAnnotation] = string(ann)
	cm.Data = map[string]string{ConfigFile: string(data)}
	cm.BinaryData = nil

	if err := w.Update(ctx, &cm); err != nil {
		return false, fmt.Errorf("budgets: update ConfigMap %s/%s: %w", rl.Namespace, rl.Name, err)
	}

	return changed, nil
}

func current(cm *corev1.ConfigMap, data []byte) bool {
	for k, v := range renderedLabels() {
		if cm.Labels[k] != v {
			return false
		}
	}

	return len(cm.Data) == 1 && len(cm.BinaryData) == 0 && cm.Data[ConfigFile] == string(data)
}

func renderedLabels() map[string]string {
	return map[string]string{ManagedByLabel: ManagedByPortal, "app.kubernetes.io/component": "budgets"}
}

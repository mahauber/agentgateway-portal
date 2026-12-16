package alerts

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/keys"
)

type mutableKeys struct {
	mu   sync.Mutex
	list []keys.Key
}

func (m *mutableKeys) List(context.Context) ([]keys.Key, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return slices.Clone(m.list), nil
}

func (m *mutableKeys) set(k keys.Key) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.list = []keys.Key{k}
}

func TestNotifier_RunOnce_rotationDueOncePerDueDate(t *testing.T) {
	t.Parallel()

	lister := &mutableKeys{}
	lister.set(dueKey("team-a", testNow.Add(-31*day)))

	f := newFixture([]Gateway{{Name: "default", Keys: lister}}, "")

	run := func(what string, want ...string) {
		t.Helper()

		if err := f.n.RunOnce(t.Context()); err != nil {
			t.Fatalf("%s: %v", what, err)
		}

		if got := strings.Join(f.poster.take(), "\n"); got != strings.Join(want, "\n") {
			t.Errorf("%s: sent\n%s\nwant\n%s", what, got, strings.Join(want, "\n"))
		}
	}

	run("due since yesterday", "team:rotation_due default/team-a 20261215")
	run("still due")

	lister.set(dueKey("team-a", testNow))
	run("rotated today")

	*f.clock = testNow.Add(30 * day)

	run("due again a rotation later", "team:rotation_due default/team-a 20270115")
	run("still due again")
}

func TestNotifier_RunOnce_trimsTheHistory(t *testing.T) {
	t.Parallel()

	f := newFixture(nil, "")

	for _, name := range []string{"team", "other"} {
		if _, err := f.n.Test(t.Context(), name); err != nil {
			t.Fatal(err)
		}
	}

	*f.clock = testNow.AddDate(0, 13, 0)

	if _, err := f.n.Test(t.Context(), "team"); err != nil {
		t.Fatal(err)
	}

	if err := f.n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	if got := f.ledger.summary(); !slices.Equal(got, []string{"test /team 0 team sent 1", "test /other 0 other sent 1", "test /team 0 team sent 1"}) {
		t.Errorf("after exactly 13 months the history = %q, want all three", got)
	}

	*f.clock = f.clock.Add(time.Second)

	if err := f.n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	if got := f.ledger.summary(); !slices.Equal(got, []string{"test /team 0 team sent 1"}) {
		t.Errorf("history = %q, want only the newest test", got)
	}

	if !strings.Contains(f.logs.String(), "alert history trimmed") {
		t.Errorf("logs do not say the history was trimmed:\n%s", f.logs.String())
	}
}

func TestNotifier_retentionMonths(t *testing.T) {
	t.Parallel()

	f := newFixture(nil, "")
	if f.n.opts.RetentionMonths != 13 {
		t.Errorf("default retention = %d months, want 13", f.n.opts.RetentionMonths)
	}

	n := NewNotifier(nil, f.usage, f.ledger, f.poster, Options{RetentionMonths: 2}, nil)
	if n.opts.RetentionMonths != 2 {
		t.Errorf("retention = %d months, want 2", n.opts.RetentionMonths)
	}
}

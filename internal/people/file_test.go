package people

import (
	"errors"
	"io"
	"strconv"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

func nothing(io.Writer) error { return nil }

func sent(*file) error { return nil }

func TestLane_oneFilePerPerson(t *testing.T) {
	t.Parallel()

	l := newLane()
	err := l.run("a", MaxFileBytes, nothing, func(*file) error {
		if err := l.run("a", MaxFileBytes, nothing, sent); !errors.Is(err, ErrBusy) {
			t.Errorf("a second file while the first is sent = %v, want ErrBusy", err)
		}

		return l.run("b", MaxFileBytes, nothing, sent)
	})

	if err = errors.Join(err, l.run("a", MaxFileBytes, nothing, sent)); err != nil {
		t.Error(err)
	}
}

func TestLane_oneBuildAtATime(t *testing.T) {
	t.Parallel()

	l := newLane()

	if err := l.run("a", MaxFileBytes, func(io.Writer) error {
		if err := l.run("b", MaxFileBytes, nothing, sent); !errors.Is(err, ErrBusy) {
			t.Errorf("a second build = %v, want ErrBusy", err)
		}

		return nil
	}, sent); err != nil {
		t.Error(err)
	}
}

func fillLane(t *testing.T, l *lane, n int) {
	t.Helper()

	built := false
	busy := l.run(strconv.Itoa(n), MaxFileBytes, func(io.Writer) error {
		built = true

		return nil
	}, func(*file) error {
		fillLane(t, l, n+1)

		return nil
	})

	if expected := n >= MaxFiles; errors.Is(busy, ErrBusy) != expected || built == expected {
		t.Errorf("file %d = %v, built %t; want %d at once", n+1, busy, built, MaxFiles)
	}
}

func TestLane_maxFiles(t *testing.T) {
	t.Parallel()

	l := newLane()
	fillLane(t, l, 0)

	if l.reserved != 0 || len(l.people) != 0 || l.building {
		t.Errorf("after every file the lane holds %+v", l)
	}
}

func TestLane_failures(t *testing.T) {
	t.Parallel()

	l := newLane()
	failure := errors.New("no")
	big := func(w io.Writer) error {
		_, err := io.Copy(w, &noise{left: 3 * chunkBytes})

		return err
	}

	if err := l.run("a", chunkBytes, big, sent); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a file beyond the limit = %v, want ErrTooLarge", err)
	}

	if err := l.run("a", chunkBytes, func(io.Writer) error { return failure }, sent); !errors.Is(err, failure) {
		t.Errorf("a build that fails = %v", err)
	}

	if err := l.run("a", chunkBytes, nothing, func(*file) error { return failure }); !errors.Is(err, failure) {
		t.Errorf("a send that fails = %v", err)
	}

	func() {
		defer func() { _ = recover() }()

		_ = l.run("a", chunkBytes, func(io.Writer) error { panic("no") }, sent)
	}()

	if l.reserved != 0 || len(l.people) != 0 || l.building {
		t.Errorf("after failures the lane holds %+v", l)
	}
}

type noise struct {
	left int
	x    uint32
}

func (n *noise) Read(b []byte) (int, error) {
	if n.left <= 0 {
		return 0, io.EOF
	}

	for i := range b {
		n.x = n.x*1664525 + 1013904223
		b[i] = byte(n.x >> 24)
	}

	n.left -= len(b)

	return len(b), nil
}

func TestOwnerHistory(t *testing.T) {
	t.Parallel()

	noon := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	first, second := revision(1, contactOf("a")), revision(2, contactOf("b"))
	first.Time, second.Time = noon, noon.Add(time.Hour)

	c := cluster{}
	c.Revisions = append(c.Revisions, first, second)
	_, history := ownership(c)

	for at, expected := range map[time.Time]string{
		noon.Add(-time.Hour): "a@example.org", noon: "a@example.org", noon.Add(59 * time.Minute): "a@example.org",
		noon.Add(time.Hour): "b@example.org", noon.Add(48 * time.Hour): "b@example.org",
	} {
		if got := history.at("k", at).Email; got != expected {
			t.Errorf("owner at %s = %q, want %q", at, got, expected)
		}
	}

	if got := history.at("unknown", noon); !got.IsZero() {
		t.Errorf("owner of an unknown key = %+v", got)
	}
}

func contactOf(name string) identity.Contact {
	return identity.Contact{Kind: identity.ContactPerson, Email: name + "@example.org"}
}

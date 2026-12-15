package keys

import (
	"testing"
	"time"
)

func intervalsOf(t *testing.T, s *Service, name string) []string {
	t.Helper()

	out := []string{}
	for _, obj := range secretsOf(t, s, name) {
		out = append(out, obj.Name+"="+obj.Annotations[AnnotationRotationInterval])
	}

	return out
}

func TestService_rotationInterval(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	clk := &clock{t: testNow}

	s, err := New(c, c, Options{Namespace: ns, RotationIntervals: []time.Duration{30 * day, 90 * day}, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()

	_, _, err = s.Create(ctx, admin1, CreateInput{Name: "odd", Settings: withInterval(60 * day)})
	expectInvalid(t, "Create with an interval not offered", err)

	k, _, err := s.Create(ctx, admin1, CreateInput{Name: "sched", Settings: withInterval(90 * day)})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "created interval and due time", []any{k.RotationInterval, k.RotationDue()}, []any{90 * day, testNow.Add(90 * day)})
	expect(t, "annotations after create", intervalsOf(t, s, "sched"), []string{"vk-sched-1=90"})

	revs := revisionsOf(t, s, "sched")
	expect(t, "created revision", *revs[len(revs)-1].Change.After.RotationIntervalDays, 90)

	clk.Add(10 * day)

	if _, _, err := s.Rotate(ctx, admin1, "sched", RotateInput{Overlap: day, Reason: "routine"}); err != nil {
		t.Fatal(err)
	}

	k, _, err = s.Get(ctx, "sched")
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "due time after the rotation", k.RotationDue(), testNow.Add(100*day))
	expect(t, "annotations after rotate", intervalsOf(t, s, "sched"), []string{"vk-sched-1=90", "vk-sched-2=90"})

	monthly := 30 * day

	k, err = s.Edit(ctx, admin1, "sched", k.ResourceVersion, EditInput{RotationInterval: &monthly, Reason: "stricter"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "edited interval and due time", []any{k.RotationInterval, k.RotationDue()}, []any{30 * day, testNow.Add(40 * day)})
	expect(t, "annotations after edit", intervalsOf(t, s, "sched"), []string{"vk-sched-1=30", "vk-sched-2=30"})

	revs = revisionsOf(t, s, "sched")
	last := revs[len(revs)-1]
	expect(t, "updated revision", []int{*last.Change.Before.RotationIntervalDays, *last.Change.After.RotationIntervalDays}, []int{90, 30})

	only90 := 90 * day

	strict, err := New(c, c, Options{Namespace: ns, RotationIntervals: []time.Duration{only90}, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}

	purpose := "kept"

	k, err = strict.Edit(ctx, admin1, "sched", k.ResourceVersion, EditInput{Purpose: &purpose, Reason: "no change of interval"})
	if err != nil {
		t.Fatalf("an edit that keeps an interval no longer offered: %v", err)
	}

	sixty := 60 * day
	_, err = strict.Edit(ctx, admin1, "sched", k.ResourceVersion, EditInput{RotationInterval: &sixty, Reason: "odd"})
	expectInvalid(t, "Edit to an interval not offered", err)

	none := time.Duration(0)

	k, err = strict.Edit(ctx, admin1, "sched", k.ResourceVersion, EditInput{RotationInterval: &none, Reason: "manual only"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "without interval", []any{k.RotationInterval, k.RotationDue().IsZero()}, []any{time.Duration(0), true})
	expect(t, "annotations without interval", intervalsOf(t, s, "sched"), []string{"vk-sched-1=", "vk-sched-2="})
}

func TestService_maxLifetimeLowered(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	clk := &clock{t: testNow}

	s, err := New(c, c, Options{Namespace: ns, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	v := validSettings()
	v.Expires = testNow.AddDate(0, 11, 0)

	k, _, err := s.Create(ctx, admin1, CreateInput{Name: "long", Settings: v})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "beyond the lifetime it was issued under", s.BeyondMaxLifetime(k, testNow), false)

	lowered, err := New(c, c, Options{Namespace: ns, MaxLifetime: 90 * day, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "beyond the lowered lifetime", lowered.BeyondMaxLifetime(k, testNow), true)

	later := testNow.Add(120 * day)
	_, err = lowered.Edit(ctx, admin1, "long", k.ResourceVersion, EditInput{Expires: &later, Reason: "still too long"})
	expectInvalid(t, "Edit to an expiry beyond the lowered lifetime", err)

	purpose := "unchanged expiry"

	k, err = lowered.Edit(ctx, admin1, "long", k.ResourceVersion, EditInput{Purpose: &purpose, Reason: "other field"})
	if err != nil {
		t.Fatalf("an edit that keeps the expiry: %v", err)
	}

	within := testNow.Add(90 * day)

	k, err = lowered.Edit(ctx, admin1, "long", k.ResourceVersion, EditInput{Expires: &within, Reason: "policy"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "beyond the lowered lifetime after the edit", lowered.BeyondMaxLifetime(k, testNow), false)
}

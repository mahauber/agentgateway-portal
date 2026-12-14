//go:build integration

package journal

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func priceLossEntries() []Entry {
	at := func(d, h, m int) time.Time { return time.Date(2026, time.November, d, h, m, 0, 0, time.UTC) }
	n := 0
	call := func(t time.Time, kind usage.CallerKind, caller, model, realModel, cost string, unpriced bool) Entry {
		n++
		e := entryAt(t, fmt.Sprintf("r%02d", n), caller, model, cost)
		e.CallerKind, e.RealModel, e.Unpriced = kind, realModel, unpriced

		return e
	}
	key := func(t time.Time, caller, model, realModel, cost string, unpriced bool) Entry {
		return call(t, usage.VirtualKey, caller, model, realModel, cost, unpriced)
	}

	return []Entry{
		key(at(8, 9, 0), "team-a", "chat-large", "chat-large", "0.02", false),
		call(at(9, 15, 30), usage.Person, "employee1", "chat-large", "chat-large", "0.03", false),
		key(at(9, 15, 31), "team-a", "chat-large", "chat-large", "0", true),
		key(at(10, 8, 0), "team-a", "chat-large", "chat-large", "0", true),
		key(at(10, 9, 0), "team-b", "chat-large", "chat-large", "0", true),

		key(at(8, 10, 0), "team-a", "embed", "embed", "0", false),
		key(at(10, 10, 0), "team-a", "embed", "embed", "0", false),

		key(at(8, 11, 0), "team-a", "preview", "preview", "0", true),
		key(at(10, 11, 0), "team-a", "preview", "preview", "0", true),

		key(at(8, 12, 0), "team-a", "restored", "restored", "0.01", false),
		key(at(9, 12, 0), "team-a", "restored", "restored", "0", true),
		key(at(10, 6, 0), "team-a", "restored", "restored", "0.01", false),

		key(at(2, 12, 0), "team-a", "stale", "stale", "0.01", false),
		key(at(9, 12, 0), "team-a", "stale", "stale", "0", true),

		key(at(10, 7, 0), "team-a", "low", "small-a", "0.01", false),
		key(at(10, 7, 1), "team-a", "low", "small-b", "0.01", false),
		key(at(10, 7, 2), "team-a", "low", "small-b", "0", true),
		key(at(10, 7, 3), "team-a", "low", "small-a", "0.01", false),
	}
}

func TestStorePriceLosses(t *testing.T) {
	t.Parallel()

	j, _ := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	if _, err := j.Write(t.Context(), priceLossEntries()); err != nil {
		t.Fatal(err)
	}

	since := testNow.Add(-usage.PriceLossWindow)

	tests := []struct {
		name     string
		kind     usage.CallerKind
		caller   string
		expected []usage.PriceLoss
	}{
		{
			name: "every caller",
			expected: []usage.PriceLoss{
				{
					Gateway: "default", Model: "low", RealModel: "small-b", LastPriced: time.Date(2026, time.November, 10, 7, 1, 0, 0, time.UTC),
					FirstUnpriced: time.Date(2026, time.November, 10, 7, 2, 0, 0, time.UTC), Unpriced: 1,
				},
				{
					Gateway: "default", Model: "chat-large", RealModel: "chat-large", LastPriced: time.Date(2026, time.November, 9, 15, 30, 0, 0, time.UTC),
					FirstUnpriced: time.Date(2026, time.November, 9, 15, 31, 0, 0, time.UTC), Unpriced: 3,
				},
			},
		},
		{
			name: "one key", kind: usage.VirtualKey, caller: "team-b",
			expected: []usage.PriceLoss{{
				Gateway: "default", Model: "chat-large", RealModel: "chat-large", LastPriced: time.Date(2026, time.November, 9, 15, 30, 0, 0, time.UTC),
				FirstUnpriced: time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC), Unpriced: 1,
			}},
		},
		{name: "a key without calls after the loss", kind: usage.VirtualKey, caller: "team-c", expected: []usage.PriceLoss{}},
		{name: "a person of the same name", kind: usage.Person, caller: "team-b", expected: []usage.PriceLoss{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			losses, err := j.PriceLosses(t.Context(), since, "", tt.kind, tt.caller)
			if err != nil {
				t.Fatal(err)
			}

			if !slices.Equal(losses, tt.expected) {
				t.Errorf("PriceLosses() = %+v, want %+v", losses, tt.expected)
			}
		})
	}
}

func TestStorePriceLosses_none(t *testing.T) {
	t.Parallel()

	j, _ := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)

	losses, err := j.PriceLosses(t.Context(), testNow.Add(-usage.PriceLossWindow), "", "", "")
	if err != nil || losses == nil || len(losses) != 0 {
		t.Fatalf("PriceLosses() of an empty journal = %#v, %v; want an empty list", losses, err)
	}

	if _, err := j.Write(t.Context(), priceLossEntries()); err != nil {
		t.Fatal(err)
	}

	losses, err = j.PriceLosses(t.Context(), time.Date(2026, time.November, 10, 7, 2, 0, 0, time.UTC), "", "", "")
	if err != nil || len(losses) != 0 {
		t.Errorf("PriceLosses() after the last loss = %+v, %v; want none, since no price was seen in the window", losses, err)
	}
}

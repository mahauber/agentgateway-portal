package keys

import (
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

func TestStatusOf(t *testing.T) {
	t.Parallel()

	key := func(expires time.Time, gens ...time.Time) Key {
		k := Key{Managed: true, MonthlyBudget: 10 * money.PerEuro, Expires: expires}
		for i, g := range gens {
			k.Generations = append(k.Generations, Generation{Number: i + 1, Expires: g})
		}

		return k
	}
	withMode := func(k Key, m budget.Mode) Key {
		k.BudgetMode = m

		return k
	}
	far := testNow.AddDate(0, 2, 0)

	tests := []struct {
		name       string
		key        Key
		spend      money.Units
		spendKnown bool
		expected   Status
	}{
		{name: "active", key: key(far, far), spendKnown: true, expected: StatusActive},
		{name: "foreign", key: Key{Settings: Settings{Expires: far}}, expected: StatusForeign},
		{name: "revoked wins over everything", key: Key{Ended: ActionRevoked}, spend: 20 * money.PerEuro, spendKnown: true, expected: StatusRevoked},
		{name: "removed", key: Key{Managed: true, Ended: ActionRemoved, Settings: Settings{Expires: far}}, expected: StatusRemoved},
		{name: "expired", key: key(testNow, testNow), expected: StatusExpired},
		{name: "expired wins over budget", key: key(testNow.Add(-time.Hour), testNow), spend: 20 * money.PerEuro, spendKnown: true, expected: StatusExpired},
		{name: "budget used", key: key(far, far), spend: 10 * money.PerEuro, spendKnown: true, expected: StatusBudgetUsed},
		{name: "budget unknown", key: key(far, far), spend: 10 * money.PerEuro, expected: StatusActive},
		{name: "soft budget over", key: withMode(key(far, far), budget.Soft), spend: 10 * money.PerEuro, spendKnown: true, expected: StatusOverBudget},
		{name: "throttled", key: withMode(key(far, far), budget.Throttle), spend: 11 * money.PerEuro, spendKnown: true, expected: StatusThrottled},
		{name: "throttle key below budget", key: withMode(key(far, far), budget.Throttle), spend: 9 * money.PerEuro, spendKnown: true, expected: StatusActive},
		{name: "rotating", key: key(far, testNow.Add(day), far), expected: StatusRotating},
		{name: "rotated, old generation expired", key: key(far, testNow.Add(-day), far), expected: StatusActive},
		{name: "expiring in seven days", key: key(testNow.Add(7*day), testNow.Add(7*day)), expected: StatusExpiring},
		{name: "eight days left", key: key(testNow.Add(8*day), testNow.Add(8*day)), expected: StatusActive},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := StatusOf(tt.key, tt.spend, tt.spendKnown, testNow); got != tt.expected {
				t.Errorf("StatusOf() = %s, want %s", got, tt.expected)
			}
		})
	}
}

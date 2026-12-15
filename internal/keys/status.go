package keys

import (
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

// Status is the state of a key as the key list shows it.
type Status string

// The statuses of a key, in the order in which they take precedence.
const (
	StatusRevoked    Status = "revoked"
	StatusRemoved    Status = "removed"
	StatusForeign    Status = "foreign"
	StatusExpired    Status = "expired"
	StatusBudgetUsed Status = "budget_used"
	StatusOverBudget Status = "over_budget"
	StatusThrottled  Status = "throttled"
	StatusRotating   Status = "rotating"
	StatusExpiring   Status = "expiring"
	StatusActive     Status = "active"
)

// ExpiringWithin is how close to its expiry a key counts as expiring.
const ExpiringWithin = 7 * 24 * time.Hour

// StatusOf returns the status of k at now. spend is what the key spent this month; spendKnown
// reports whether the journal could tell.
func StatusOf(k Key, spend money.Units, spendKnown bool, now time.Time) Status {
	if k.Ended == ActionRevoked {
		return StatusRevoked
	}

	if k.Ended == ActionRemoved {
		return StatusRemoved
	}

	if !k.Managed {
		return StatusForeign
	}

	if !k.Expires.After(now) {
		return StatusExpired
	}

	if spendKnown && spend >= k.MonthlyBudget {
		return usedUp(k.BudgetMode)
	}

	live := 0

	for _, g := range k.Generations {
		if g.Expires.After(now) {
			live++
		}
	}

	if live > 1 {
		return StatusRotating
	}

	if k.Expires.Sub(now) <= ExpiringWithin {
		return StatusExpiring
	}

	return StatusActive
}

func usedUp(m budget.Mode) Status {
	switch m {
	case budget.Soft:
		return StatusOverBudget
	case budget.Throttle:
		return StatusThrottled
	case budget.Hard:
	}

	return StatusBudgetUsed
}

// RotationDue returns when the newest generation of a managed key with a rotation interval falls
// due for rotation: its issue time plus the interval. It is zero for any other key.
func (k Key) RotationDue() time.Time {
	if !k.Managed || k.Ended != "" || k.RotationInterval <= 0 || k.Issued.IsZero() {
		return time.Time{}
	}

	return k.Issued.Add(k.RotationInterval)
}

// RotationDueAt reports whether the rotation of k is due at now; an expired key is never due.
func (k Key) RotationDueAt(now time.Time) bool {
	due := k.RotationDue()

	return !due.IsZero() && !due.After(now) && k.Expires.After(now)
}

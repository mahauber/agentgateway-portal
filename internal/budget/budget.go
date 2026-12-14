// Package budget holds what every kind of budget shares: what happens to calls once it is used
// up, and the shares of it at which the portal warns.
package budget

import (
	"errors"
	"fmt"
	"slices"

	"github.com/mahauber/agentgateway-portal/internal/money"
)

// Mode is what the gateway does with calls once a budget is used up.
type Mode string

// The budget modes. Hard refuses calls with 429 until the month ends, Soft never refuses calls
// for the budget and only warns, Throttle lets calls go on at a low rate.
const (
	Hard     Mode = "hard"
	Soft     Mode = "soft"
	Throttle Mode = "throttle"
)

// Modes lists every mode in the order the UI offers them.
var Modes = []Mode{Hard, Soft, Throttle}

// Valid reports whether m is one of Modes.
func (m Mode) Valid() bool {
	return slices.Contains(Modes, m)
}

// ParseModes reads a list of mode names, each at most once.
func ParseModes(names []string) ([]Mode, error) {
	if len(names) == 0 {
		return nil, errors.New("must name at least one budget mode")
	}

	out := make([]Mode, 0, len(names))

	for _, n := range names {
		m := Mode(n)
		if !m.Valid() {
			return nil, fmt.Errorf("unknown budget mode %q", n)
		}

		if slices.Contains(out, m) {
			return nil, fmt.Errorf("budget mode %q is listed twice", n)
		}

		out = append(out, m)
	}

	return out, nil
}

// Thresholds are shares of a budget in percent, ascending, at which the portal warns.
type Thresholds []int

// ParseThresholds checks that each share lies between 1 and 1000 percent and that they ascend.
func ParseThresholds(values []int) (Thresholds, error) {
	prev := 0

	for _, v := range values {
		if v < 1 || v > 1000 {
			return nil, fmt.Errorf("threshold %d must lie between 1 and 1000", v)
		}

		if v <= prev {
			return nil, errors.New("thresholds must ascend")
		}

		prev = v
	}

	return Thresholds(slices.Clone(values)), nil
}

// Reached returns the highest threshold that spend has reached of limit, or 0 when it reached
// none or limit is not positive.
func (t Thresholds) Reached(spend, limit money.Units) int {
	if limit <= 0 {
		return 0
	}

	reached := 0

	for _, v := range t {
		if int64(spend)*100 >= int64(limit)*int64(v) {
			reached = v
		}
	}

	return reached
}

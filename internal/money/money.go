// Package money holds amounts in the installation's currency as whole hundred-thousandths of
// its unit, the unit in which the rate limit service counts budgets.
package money

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strings"
)

// Units is an amount in hundred-thousandths of a currency unit.
type Units int64

// PerUnit is the number of units in one currency unit.
const PerUnit Units = 100_000

const scale = 5

var (
	exactDecimal = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,5})?$`)
	perUnit      = big.NewRat(int64(PerUnit), 1)
	errRange     = errors.New("money: amount out of range")
)

// Parse reads a non-negative amount such as "1.24" with at most five decimals.
func Parse(s string) (Units, error) {
	if !exactDecimal.MatchString(s) {
		return 0, fmt.Errorf("money: %q is not a decimal amount with at most %d decimals", s, scale)
	}

	return Round(s)
}

// Round reads a decimal number, also with an exponent such as "1e-05", and rounds it to units,
// halves away from zero.
func Round(s string) (Units, error) {
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return 0, fmt.Errorf("money: %q is not a number", s)
	}

	return FromRat(r)
}

// FromRat rounds an amount in currency units to units, halves away from zero.
func FromRat(amount *big.Rat) (Units, error) {
	scaled := new(big.Rat).Mul(amount, perUnit)
	num, den := scaled.Num(), scaled.Denom()

	q, m := new(big.Int).QuoRem(num, den, new(big.Int))
	if twice := new(big.Int).Mul(m.Abs(m), big.NewInt(2)); twice.Cmp(den) >= 0 {
		if num.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}

	if !q.IsInt64() {
		return 0, errRange
	}

	return Units(q.Int64()), nil
}

// String formats u in currency units with at least two and at most five decimals, such as "1.24", "1.00"
// or "0.0081".
func (u Units) String() string {
	sign, whole, rest := "", u/PerUnit, u%PerUnit

	if u < 0 {
		sign, whole, rest = "-", -whole, -rest
	}

	frac := strings.TrimRight(fmt.Sprintf("%05d", int64(rest)), "0")

	for len(frac) < 2 {
		frac += "0"
	}

	return fmt.Sprintf("%s%d.%s", sign, int64(whole), frac)
}

// MarshalJSON writes u as a decimal string in currency units.
func (u Units) MarshalJSON() ([]byte, error) {
	return json.Marshal(u.String())
}

// UnmarshalJSON reads an amount in currency units given as a JSON number or a decimal string and rounds it
// to units.
func (u *Units) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		var n json.Number
		if err := json.Unmarshal(b, &n); err != nil {
			return fmt.Errorf("money: %s is neither a number nor a string", b)
		}

		s = n.String()
	}

	v, err := Round(s)
	if err != nil {
		return err
	}

	*u = v

	return nil
}

// Percent returns part as a percentage of whole, rounded half up. It returns 0 when whole is not
// positive.
func Percent(part, whole Units) int {
	if whole <= 0 || part <= 0 {
		return 0
	}

	p := new(big.Int).Mul(big.NewInt(int64(part)), big.NewInt(200))
	p.Add(p, big.NewInt(int64(whole)))
	p.Quo(p, big.NewInt(2*int64(whole)))

	if !p.IsInt64() || p.Int64() > math.MaxInt32 {
		return math.MaxInt32
	}

	return int(p.Int64())
}

// Sum adds decimal amounts exactly and rounds the total to units.
func Sum(amounts ...string) (Units, error) {
	total := new(big.Rat)

	for _, a := range amounts {
		r, ok := new(big.Rat).SetString(a)
		if !ok {
			return 0, fmt.Errorf("money: %q is not a number", a)
		}

		total.Add(total, r)
	}

	return FromRat(total)
}

package budgets

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

// The reasons of an Outcome.
const (
	ReasonRendered          = "Rendered"
	ReasonOverridden        = "Overridden"
	ReasonUnknownDescriptor = "UnknownDescriptor"
	ReasonPersonEntry       = "PersonEntry"
	ReasonInvalid           = "Invalid"
)

// MaxValueLength is the longest value an amount may name, in bytes.
const MaxValueLength = 255

var probeValue = strings.Repeat("~", MaxValueLength+1)

// Outcome is what became of one amount in a render.
type Outcome struct {
	Amount  Amount
	Source  Source
	Reason  string
	Message string
}

// Rendered reports whether the amount is part of the configuration.
func (o Outcome) Rendered() bool { return o.Reason == ReasonRendered }

// CheckValues checks the values of an amount of dim, as the API and the render do.
func CheckValues(dim Dimension, values []string) error {
	if len(values) > dim.MaxValues() {
		if dim.Organisation() {
			return errors.New("the organisation-wide budget has one amount without values")
		}

		if dim.Person() >= 0 && len(values) > dim.Person() {
			return fmt.Errorf("an amount may not name the %s: a person gets more through a raise", dim.Entries[dim.Person()].Label)
		}

		return fmt.Errorf("the descriptor %s has %d entries", dim.ID(), len(dim.Entries))
	}

	return checkValues(values)
}

func checkValues(values []string) error {
	for _, v := range values {
		switch {
		case v == "":
			return errors.New("a value must not be empty")
		case len(v) > MaxValueLength:
			return fmt.Errorf("a value must have at most %d bytes", MaxValueLength)
		case !utf8.ValidString(v):
			return errors.New("a value must be valid UTF-8")
		case strings.ContainsFunc(v, unprintable):
			return errors.New("a value must not contain control characters or the non-characters U+FFFE and U+FFFF, which the rate limit service cannot read")
		case strings.Contains(v, "*"):
			return errors.New("a value must not contain '*', which the rate limit service reads as a wildcard")
		}
	}

	return nil
}

// CheckAmounts checks a list of amounts on its own, without the policies: each names a descriptor,
// valid values and units the service takes, and no two size the same budget.
func CheckAmounts(list []Amount) error {
	seen := map[string]bool{}

	var errs []error

	for i, a := range list {
		var err error

		switch {
		case len(a.Descriptor) == 0 || slices.Contains(a.Descriptor, ""):
			err = errors.New("the descriptor must name its entries")
		case len(a.Values) > len(a.Descriptor):
			err = fmt.Errorf("the descriptor %s has %d entries", DimensionID(a.Descriptor), len(a.Descriptor))
		case a.Units < 0 || a.Units > ratelimit.MaxUnits:
			err = fmt.Errorf("the amount must lie between 0 and %d units", uint32(ratelimit.MaxUnits))
		case seen[a.Key()]:
			err = errors.New("another amount sizes the same budget")
		default:
			err = checkValues(a.Values)
		}

		if err != nil {
			errs = append(errs, fmt.Errorf("amount %d (%s %q): %w", i+1, DimensionID(a.Descriptor), a.Values, err))
		}

		seen[a.Key()] = true
	}

	return errors.Join(errs...)
}

func unprintable(r rune) bool {
	return unicode.IsControl(r) || r == 0xFFFE || r == 0xFFFF
}

// Path returns the configuration path of an amount of the entry names with values: one entry per
// name, the values first, the rest open.
func Path(names, values []string) []ratelimit.Entry {
	out := make([]ratelimit.Entry, 0, len(names))
	for i, n := range names {
		e := ratelimit.Entry{Key: n}
		if i < len(values) {
			e.Value = values[i]
		}

		out = append(out, e)
	}

	return out
}

// Probe returns the descriptor the portal sends to ask for an amount's limit: its values, and for
// each open entry a value no amount names.
func Probe(names, values []string) []ratelimit.Entry {
	out := Path(names, values)
	for i := len(values); i < len(out); i++ {
		out[i].Value = probeValue
	}

	return out
}

// Key identifies what an amount sizes: the entry names and the values.
func Key(names, values []string) string {
	return strings.Join(names, "\x1f") + "\x00" + strings.Join(values, "\x1f")
}

// Render builds the configuration of the domain from the defaults and the portal's amounts; a
// portal amount takes precedence over a default of the same descriptor and values. An amount of a
// descriptor's default also applies below the values that have an amount of their own for a
// shorter descriptor (ratelimit.Config.InheritOpen). It returns the configuration and the outcome
// of every amount, sorted by key, the portal's before an overridden default.
func Render(domain string, dims []Dimension, defaults, portal []Amount) (*ratelimit.Config, []Outcome) {
	byKey := map[string]int{}
	out := make([]Outcome, 0, len(defaults)+len(portal))

	for _, a := range defaults {
		byKey[a.Key()] = len(out)
		out = append(out, Outcome{Amount: a, Source: SourceDefault})
	}

	for _, a := range portal {
		if i, ok := byKey[a.Key()]; ok {
			out[i].Reason, out[i].Message = ReasonOverridden, "an amount set in the portal takes precedence"
		}

		out = append(out, Outcome{Amount: a, Source: SourcePortal})
	}

	slices.SortStableFunc(out, func(x, y Outcome) int {
		if c := strings.Compare(x.Amount.Key(), y.Amount.Key()); c != 0 {
			return c
		}

		return strings.Compare(string(y.Source), string(x.Source))
	})

	cfg := ratelimit.New(domain)

	for i := range out {
		o := &out[i]
		if o.Reason == ReasonOverridden {
			continue
		}

		o.Reason, o.Message = check(o.Amount, dims)

		if o.Rendered() {
			if err := cfg.Add(Path(o.Amount.Descriptor, o.Amount.Values), uint32(o.Amount.Units)); err != nil { //nolint:gosec // check refuses units out of range
				o.Reason, o.Message = ReasonInvalid, err.Error()
			}
		}
	}

	if err := cfg.InheritOpen(); err != nil {
		for i := range out {
			if out[i].Rendered() {
				out[i].Reason, out[i].Message = ReasonInvalid, err.Error()
			}
		}

		cfg = ratelimit.New(domain)
	}

	return cfg, out
}

func check(a Amount, dims []Dimension) (string, string) {
	dim, ok := Discovery{Dimensions: dims}.Dimension(a.Descriptor)
	if !ok {
		return ReasonUnknownDescriptor, "no budget descriptor of the gateway's policies has the entries " + DimensionID(a.Descriptor)
	}

	if err := CheckValues(dim, a.Values); err != nil {
		if p := dim.Person(); p >= 0 && len(a.Values) > p {
			return ReasonPersonEntry, err.Error()
		}

		return ReasonInvalid, err.Error()
	}

	if a.Units < 0 || a.Units > ratelimit.MaxUnits {
		return ReasonInvalid, fmt.Sprintf("the amount must lie between 0 and %d units", uint32(ratelimit.MaxUnits))
	}

	return ReasonRendered, ""
}

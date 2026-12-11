package journal

import (
	"math/big"
	"strings"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
)

func (m Mapping) split(attrs map[string]*commonpb.AnyValue, total string) (Split, bool) {
	input, ok := new(big.Rat).SetString(total)
	if !ok {
		return Split{}, false
	}

	scale := fractionDigits(total)

	var parts [3]*big.Rat

	for i, names := range [...][]string{m.CostOutput, m.CostCacheRead, m.CostCacheWrite} {
		part, partScale, ok := sumOf(attrs, names)
		if !ok {
			return Split{}, false
		}

		parts[i] = part
		scale = max(scale, partScale)

		input.Sub(input, part)
	}

	if input.Sign() < 0 {
		return Split{}, false
	}

	text := func(r *big.Rat) string { return r.FloatString(scale) }

	return Split{Input: text(input), Output: text(parts[0]), CacheRead: text(parts[1]), CacheWrite: text(parts[2])}, true
}

func sumOf(attrs map[string]*commonpb.AnyValue, names []string) (*big.Rat, int, bool) {
	sum, scale, found := new(big.Rat), 0, false

	for _, name := range names {
		v, ok := attrs[name]
		if !ok || v.GetValue() == nil {
			continue
		}

		s, err := amount(v)
		if err != nil {
			return nil, 0, false
		}

		r, ok := new(big.Rat).SetString(s)
		if !ok {
			return nil, 0, false
		}

		sum.Add(sum, r)

		scale, found = max(scale, fractionDigits(s)), true
	}

	return sum, scale, found
}

func fractionDigits(decimal string) int {
	_, fraction, _ := strings.Cut(decimal, ".")

	return len(fraction)
}

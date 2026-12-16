package budgets

import (
	"fmt"
	"testing"
)

func benchAmounts(centres int) []Amount {
	out := []Amount{amount(tierUser, []string{"small"}, 2_000_000), amount(tierUser, []string{"large"}, 10_000_000), amount(perCC, nil, 500_000)}

	for i := range centres {
		cc := fmt.Sprintf("CC-%05d", i)
		out = append(out, amount(pot, []string{cc}, int64(100_000_000+i)), amount(perCC, []string{cc}, int64(2_000_000+i)))
	}

	return out
}

func BenchmarkRender(b *testing.B) {
	for _, centres := range []int{500, 2000} {
		list := benchAmounts(centres)

		b.Run(fmt.Sprintf("%d cost centres", centres), func(b *testing.B) {
			var size int

			for b.Loop() {
				cfg, _ := Render("budgets", dims, nil, list)

				f, err := cfg.File()
				if err != nil {
					b.Fatal(err)
				}

				size = len(f)
			}

			b.ReportMetric(float64(size), "bytes")
		})
	}
}

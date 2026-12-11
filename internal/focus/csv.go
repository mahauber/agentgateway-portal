package focus

import (
	"encoding/csv"
	"fmt"
	"io"
	"iter"
	"strings"
	"time"
)

func writeCSV(w io.Writer, v Version, rows iter.Seq2[Row, error]) error {
	c := csv.NewWriter(w)
	cols := columnsOf(v)

	if err := c.Write(names(cols)); err != nil {
		return err
	}

	c.Flush()
	flush(w)

	n := 0

	for r, err := range rows {
		if err != nil {
			return err
		}

		if err := c.Write(record(r, cols)); err != nil {
			return err
		}

		if n++; n <= flushFirst || n%flushEvery == 0 {
			c.Flush()
			flush(w)
		}
	}

	c.Flush()

	return c.Error()
}

func record(r Row, cols []column) []string {
	values := cells(r, cols)
	out := make([]string, len(values))

	for i, v := range values {
		out[i] = cell(v)
	}

	return out
}

func cell(v any) string {
	switch x := v.(type) {
	case decimal:
		return string(x)
	case string:
		return defuse(x)
	case *string:
		if x == nil {
			return ""
		}

		return defuse(*x)
	case time.Time:
		return x.UTC().Format(time.RFC3339)
	default:
		return defuse(fmt.Sprint(x))
	}
}

func defuse(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}

	return s
}

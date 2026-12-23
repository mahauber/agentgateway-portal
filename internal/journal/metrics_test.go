package journal

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMetricsServeHTTP(t *testing.T) {
	t.Parallel()

	m := NewMetrics()
	m.accepted.Add(3)
	m.duplicate.Add(1)
	m.failed.Add(2)
	m.unsplit.Add(4)
	m.unpriced.Add(6)
	m.repeated.Add(7)
	m.ignoredOf(ReasonNoCost).Add(5)

	w := httptest.NewRecorder()
	m.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))

	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain; version=0.0.4") {
		t.Errorf("content type = %q, want the Prometheus text format", ct)
	}

	for _, line := range []string{
		"# TYPE journal_records_accepted_total counter",
		"journal_records_accepted_total 3",
		"journal_records_duplicate_total 1",
		"journal_records_failed_total 2",
		"# TYPE journal_records_unsplit_total counter",
		"journal_records_unsplit_total 4",
		"# TYPE journal_records_unpriced_total counter",
		"journal_records_unpriced_total 6",
		"# TYPE journal_write_repeats_total counter",
		"journal_write_repeats_total 7",
		`journal_records_ignored_total{reason="no_cost"} 5`,
		`journal_records_ignored_total{reason="no_caller"} 0`,
		`journal_records_ignored_total{reason="invalid"} 0`,
		`journal_records_ignored_total{reason="out_of_range"} 0`,
		`journal_records_ignored_total{reason="too_many_tokens"} 0`,
	} {
		if !strings.Contains(w.Body.String(), line+"\n") {
			t.Errorf("metrics lack %q:\n%s", line, w.Body.String())
		}
	}
}

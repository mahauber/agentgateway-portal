package journal

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
)

// Metrics counts the log records the journal received, by outcome. The zero value is ready to use.
type Metrics struct {
	accepted  atomic.Uint64
	duplicate atomic.Uint64
	failed    atomic.Uint64
	unsplit   atomic.Uint64
	ignored   [len(reasons)]atomic.Uint64
}

// NewMetrics returns counters that all start at zero.
func NewMetrics() *Metrics {
	return &Metrics{}
}

// Ignored returns how many records this process ignored for reason since it started.
func (m *Metrics) Ignored(reason Reason) uint64 {
	return m.ignoredOf(reason).Load()
}

func (m *Metrics) ignoredOf(reason Reason) *atomic.Uint64 {
	i := slices.Index(reasons[:], reason)
	if i < 0 {
		i = slices.Index(reasons[:], ReasonInvalid)
	}

	return &m.ignored[i]
}

// ServeHTTP writes the counters in the Prometheus text format.
func (m *Metrics) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	var b strings.Builder

	counter(&b, "journal_records_accepted_total", "Priced model calls written to the journal.")
	fmt.Fprintf(&b, "journal_records_accepted_total %d\n", m.accepted.Load())
	counter(&b, "journal_records_duplicate_total", "Priced model calls received again and not counted twice.")
	fmt.Fprintf(&b, "journal_records_duplicate_total %d\n", m.duplicate.Load())
	counter(&b, "journal_records_ignored_total", "Log records that are not journal entries, by reason.")

	for _, r := range reasons {
		fmt.Fprintf(&b, "journal_records_ignored_total{reason=%q} %d\n", r, m.Ignored(r))
	}

	counter(&b, "journal_records_unsplit_total", "Priced model calls recorded without a cost per direction; the FOCUS export puts their whole cost on the uncached input tokens.")
	fmt.Fprintf(&b, "journal_records_unsplit_total %d\n", m.unsplit.Load())
	counter(&b, "journal_records_failed_total", "Priced model calls in export requests that could not be written; the sender retries them.")
	fmt.Fprintf(&b, "journal_records_failed_total %d\n", m.failed.Load())

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}

func counter(b *strings.Builder, name, help string) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s counter\n", name, help, name)
}

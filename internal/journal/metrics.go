package journal

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
)

// Metrics counts the log records the journal received, by outcome, and the writes it repeated. The zero value is ready to use.
type Metrics struct {
	accepted  atomic.Uint64
	duplicate atomic.Uint64
	failed    atomic.Uint64
	unsplit   atomic.Uint64
	unpriced  atomic.Uint64
	repeated  atomic.Uint64
	ignored   [len(reasons)]atomic.Uint64

	mismatchObserved atomic.Uint64
}

// NewMetrics returns counters that all start at zero.
func NewMetrics() *Metrics {
	return &Metrics{}
}

// Ignored returns how many records this process ignored for reason since it started.
func (m *Metrics) Ignored(reason Reason) uint64 {
	return m.ignoredOf(reason).Load()
}

// MismatchObserved returns how many model calls this process wrote although the sender may not
// write for their gateway, because the check was not enforced (ObserveGateways).
func (m *Metrics) MismatchObserved() uint64 {
	return m.mismatchObserved.Load()
}

// Unpriced returns how many calls without a price this process received since it started; the
// journal records them at 0.
func (m *Metrics) Unpriced() uint64 {
	return m.unpriced.Load()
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

	counter(&b, "journal_records_accepted_total", "Model calls written to the journal.")
	fmt.Fprintf(&b, "journal_records_accepted_total %d\n", m.accepted.Load())
	counter(&b, "journal_records_duplicate_total", "Model calls received again and not counted twice.")
	fmt.Fprintf(&b, "journal_records_duplicate_total %d\n", m.duplicate.Load())
	counter(&b, "journal_records_ignored_total", "Log records that are not journal entries, by reason.")

	for _, r := range reasons {
		fmt.Fprintf(&b, "journal_records_ignored_total{reason=%q} %d\n", r, m.Ignored(r))
	}

	counter(&b, "journal_records_gateway_mismatch_observed_total", "Model calls whose gateway the sender's credential may not write for, written because the intake's credential check only observes; enforced, they count as journal_records_ignored_total{reason=\"gateway_mismatch\"}.")
	fmt.Fprintf(&b, "journal_records_gateway_mismatch_observed_total %d\n", m.mismatchObserved.Load())
	counter(&b, "journal_records_unsplit_total", "Priced model calls recorded without a cost per direction; the FOCUS export puts their whole cost on the uncached input tokens.")
	fmt.Fprintf(&b, "journal_records_unsplit_total %d\n", m.unsplit.Load())
	counter(&b, "journal_records_unpriced_total", "Model calls without a price in the gateway's catalog, recorded at 0 and marked unpriced.")
	fmt.Fprintf(&b, "journal_records_unpriced_total %d\n", m.unpriced.Load())
	counter(&b, "journal_records_failed_total", "Model calls in export requests that could not be written; the sender retries them.")
	fmt.Fprintf(&b, "journal_records_failed_total %d\n", m.failed.Load())
	counter(&b, "journal_write_repeats_total", "Writes to the journal repeated after the database ended them because of a deadlock.")
	fmt.Fprintf(&b, "journal_write_repeats_total %d\n", m.repeated.Load())

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}

func counter(b *strings.Builder, name, help string) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s counter\n", name, help, name)
}

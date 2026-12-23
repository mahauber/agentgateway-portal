package people

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/mahauber/agentgateway-portal/internal/keys"
)

const dueSQL = `
SELECT id, erased_id, actions, ids, first_pass_at FROM person_request
WHERE kind = 'erasure' AND state = 'open' AND next_pass_at <= $1 ORDER BY id`

type dueErasure struct {
	ID       int64
	ErasedID string
	Actions  Actions
	IDs      storedIDs
	First    *time.Time
}

const (
	beginErasureSQL = `UPDATE person_request SET first_pass_at = coalesce(first_pass_at, $2) WHERE id = $1 AND state = 'open'`

	evidenceSQL = `UPDATE person_request SET ids = $2 WHERE id = $1 AND state = 'open'`

	closed = `ids = NULL, erased_id = CASE WHEN own THEN NULL ELSE erased_id END, next_pass_at = NULL, last_pass_at = $2, done_at = now()`

	failErasureSQL = `
UPDATE person_request SET state = 'failed', ` + closed + `, errors = $3
WHERE id = $1 AND state = 'open' AND first_pass_at IS NULL`

	notePassSQL = `
UPDATE person_request SET passes = passes + 1, last_pass_at = $2, next_pass_at = $3, errors = $4, remaining = coalesce($5, remaining)
WHERE id = $1 AND state = 'open'`

	finishErasureSQL = `
UPDATE person_request SET state = 'done', ` + closed + `, passes = passes + 1, errors = '{}', remaining = $3
WHERE id = $1 AND state = 'open'`
)

// Erase runs a pass of every erasure that is due and returns what went wrong. A pass that fails or
// stops anywhere is finished by the next one, since what was replaced no longer matches.
func (s *Service) Erase(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, dueSQL, s.now())
	if err != nil {
		return fmt.Errorf("people: read due erasures: %w", err)
	}

	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[dueErasure])
	if err != nil {
		return fmt.Errorf("people: read due erasures: %w", err)
	}

	var errs []error

	for _, d := range list {
		if err := s.pass(ctx, d); err != nil && !errors.Is(err, errErasureClosed) {
			errs = append(errs, fmt.Errorf("erasure %d: %w", d.ID, err))
		}
	}

	return errors.Join(errs...)
}

func (s *Service) pass(ctx context.Context, d dueErasure) error {
	began := s.now()
	e := s.newErasure(d.IDs.Person, d.ErasedID, d.Actions)
	e.row, e.gateways = d.ID, d.IDs.Gateways
	e.doc.spellings, e.doc.contested, e.doc.resumed = d.IDs.Spellings, d.IDs.Contested, d.First != nil

	blocked, err := e.work(ctx, d.First, began)

	switch {
	case len(blocked) > 0:
		return s.fail(ctx, d.ID, began, &BlockedError{Blockers: blocked})
	case err != nil:
		return errors.Join(err, e.note(ctx, began, began.Add(RetryAfter), err))
	case d.First == nil:
		return e.note(ctx, began, began.Add(PassEvery), nil)
	case began.Before(d.First.Add(ErasureLasts)):
		next := began.Add(PassEvery)
		if last := d.First.Add(ErasureLasts); next.After(last) {
			next = last
		}

		return e.note(ctx, began, next, nil)
	}

	if err := e.finish(ctx, began); err != nil {
		return errors.Join(err, e.note(ctx, began, began.Add(RetryAfter), err))
	}

	return nil
}

func (e *erasure) work(ctx context.Context, first *time.Time, began time.Time) ([]Blocker, error) {
	clusters, unreachable := e.s.readClusters(ctx)

	switch {
	case unreachable != nil && first == nil:
		return nil, unreachable
	case unreachable != nil:
		e.doc.contested = slices.Clone(e.person().Emails)

		return nil, errors.Join(unreachable, e.run(ctx, nil))
	}

	e.countMissing(clusters)

	if err := e.readAmounts(ctx); err != nil {
		return nil, err
	}

	if err := e.collectEvidence(ctx, clusters); err != nil {
		return nil, err
	}

	if first == nil {
		if blocked, err := e.blockers(ctx, clusters); err != nil || len(blocked) > 0 {
			return blocked, err
		}

		if _, err := e.s.pool.Exec(ctx, beginErasureSQL, e.row, began); err != nil {
			return nil, fmt.Errorf("people: begin erasure: %w", err)
		}

		if err := e.s.stopAfter("begin"); err != nil {
			return nil, err
		}
	}

	return nil, e.run(ctx, clusters)
}

func (e *erasure) countMissing(clusters []cluster) {
	for _, name := range e.gateways {
		if !slices.ContainsFunc(clusters, func(c cluster) bool { return c.gateway == name }) {
			e.left.add(leftGateways, 1)
		}
	}
}

func (e *erasure) collectEvidence(ctx context.Context, clusters []cluster) error {
	before, err := e.stored()
	if err != nil {
		return err
	}

	if err := e.readEvidence(ctx, clusters); err != nil {
		return err
	}

	slices.Sort(e.doc.contested)
	e.doc.contested = slices.Compact(e.doc.contested)

	ids, err := e.stored()
	if err != nil || ids == before {
		return err
	}

	if _, err := e.s.pool.Exec(ctx, evidenceSQL, e.row, ids); err != nil {
		return fmt.Errorf("people: keep names and contested addresses: %w", err)
	}

	return nil
}

func (e *erasure) finish(ctx context.Context, began time.Time) error {
	if err := errors.Join(e.deleteCalls(ctx), e.s.stopAfter("delete calls")); err != nil {
		return err
	}

	if _, err := e.s.pool.Exec(ctx, finishErasureSQL, e.row, began, e.left); err != nil {
		return fmt.Errorf("people: finish erasure: %w", err)
	}

	e.s.log.InfoContext(ctx, "person erased", "id", e.row)

	return nil
}

func (e *erasure) note(ctx context.Context, began, next time.Time, cause error) error {
	left := &e.left
	if cause != nil {
		left = nil
	}

	if _, err := e.s.pool.Exec(ctx, notePassSQL, e.row, began, next, errorsOf(cause), left); err != nil {
		return fmt.Errorf("people: note pass: %w", err)
	}

	return nil
}

func (s *Service) fail(ctx context.Context, id int64, at time.Time, cause *BlockedError) error {
	found := errorsOf(cause)

	if _, err := s.pool.Exec(ctx, failErasureSQL, id, at, found); err != nil {
		return fmt.Errorf("people: fail erasure: %w", err)
	}

	s.log.WarnContext(ctx, "erasure refused", "id", id, "blocked", found)

	return nil
}

func errorsOf(err error) Counts {
	out := Counts{}
	countErrors(out, err)

	return out
}

func countErrors(out Counts, err error) {
	switch e := err.(type) { //nolint:errorlint // walks the tree of joined errors itself
	case nil:
	case *BlockedError:
		for _, b := range e.Blockers {
			out.add(b.Code, 1)
		}
	case *UnavailableError:
		if errors.Is(e.Err, keys.ErrConflict) {
			out.add(failedChanged, 1)
		} else {
			out.add(failedGateway, 1)
		}
	case interface{ Unwrap() []error }:
		for _, one := range e.Unwrap() {
			countErrors(out, one)
		}
	case interface{ Unwrap() error }:
		if next := e.Unwrap(); next != nil {
			countErrors(out, next)
		} else {
			out.add(failedInternal, 1)
		}
	default:
		out.add(failedInternal, 1)
	}
}

// Eraser runs on the leader and, every Interval, runs the passes of the erasures that are due
// (Service.Erase).
type Eraser struct {
	Service  *Service
	Interval time.Duration
	Logger   *slog.Logger
}

var _ manager.LeaderElectionRunnable = (*Eraser)(nil)

// NeedLeaderElection reports that the eraser runs on the leader only.
func (*Eraser) NeedLeaderElection() bool { return true }

// Start runs what is due at once and then every Interval until ctx ends.
func (r *Eraser) Start(ctx context.Context) error {
	t := time.NewTicker(r.Interval)
	defer t.Stop()

	for {
		if err := r.Service.Erase(ctx); err != nil && ctx.Err() == nil {
			r.Logger.ErrorContext(ctx, "person erasure", "error", err)
		}

		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

const gaugesWithin = 5 * time.Second

// Collector reports the gauges person_erasures_open and person_erasures_oldest_seconds.
type Collector struct {
	service *Service
	open    *prometheus.Desc
	oldest  *prometheus.Desc
}

// NewCollector returns the collector of the erasures of s.
func NewCollector(s *Service) *Collector {
	return &Collector{
		service: s,
		open:    prometheus.NewDesc("person_erasures_open", "Erasures of people that are not finished.", nil, nil),
		oldest: prometheus.NewDesc("person_erasures_oldest_seconds",
			"Seconds since the oldest erasure that is not finished was asked for, 0 without one.", nil, nil),
	}
}

// Describe sends the descriptions of the gauges.
func (c *Collector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.open

	ch <- c.oldest
}

// Collect reads the open erasures and sends both gauges, or nothing when they cannot be read.
func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), gaugesWithin)
	defer cancel()

	n, oldest, err := c.service.OpenErasures(ctx)
	if err != nil {
		c.service.log.WarnContext(ctx, "open erasures unavailable", "error", err)

		return
	}

	age := 0.0
	if !oldest.IsZero() {
		age = max(c.service.now().Sub(oldest).Seconds(), 0)
	}

	ch <- prometheus.MustNewConstMetric(c.open, prometheus.GaugeValue, float64(n))

	ch <- prometheus.MustNewConstMetric(c.oldest, prometheus.GaugeValue, age)
}

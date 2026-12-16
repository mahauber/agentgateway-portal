package alerts

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Status is the outcome of sending an alert.
type Status string

// The outcomes. A failed alert is tried again at every evaluation until it is sent.
const (
	StatusSent   Status = "sent"
	StatusFailed Status = "failed"
)

const maxError = 500

// Entry is one alert in the history: Attempts counts the tries, Error is the reason of the last
// failed one, FirstAt and LastAt are the times of the first and the latest try.
type Entry struct {
	ID        int64
	Rule      Rule
	Gateway   string
	Subject   string
	RealModel string
	Threshold int
	Month     time.Time
	Channel   string
	Status    Status
	Attempts  int
	Error     string
	Message   string
	FirstAt   time.Time
	LastAt    time.Time
}

// Store keeps the alerts that were sent or failed in the table alert of the journal's database
// (migration 017): one row per rule, gateway, subject, real model, threshold and month, and one row
// per test message.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore returns the store on pool, whose schema journal.Migrate has brought up to date.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

const sentSQL = `SELECT EXISTS (
    SELECT FROM alert
    WHERE rule = $1 AND gateway = $2 AND subject = $3 AND real_model = $4 AND threshold = $5 AND month = $6
        AND status = 'sent' AND rule <> 'test')`

// Sent reports whether a was sent before.
func (s *Store) Sent(ctx context.Context, a Alert) (bool, error) {
	var sent bool
	if err := s.pool.QueryRow(ctx, sentSQL, a.Rule, a.Gateway, a.Subject, a.RealModel, a.Threshold, a.Month).Scan(&sent); err != nil {
		return false, fmt.Errorf("alerts: sent: %w", err)
	}

	return sent, nil
}

const entryColumns = `id, rule, gateway, subject, real_model, threshold, month, channel, status, attempts, error, message, first_at, last_at`

const recordSQL = `INSERT INTO alert (rule, gateway, subject, real_model, threshold, month, channel, status, error, message, first_at, last_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11)
ON CONFLICT (rule, gateway, subject, real_model, threshold, month) WHERE rule <> 'test' DO UPDATE SET
    channel = EXCLUDED.channel, status = EXCLUDED.status, attempts = alert.attempts + 1,
    error = EXCLUDED.error, message = EXCLUDED.message, last_at = EXCLUDED.last_at
WHERE alert.status <> 'sent'
RETURNING ` + entryColumns

const testSQL = `INSERT INTO alert (rule, gateway, subject, real_model, threshold, month, channel, status, error, message, first_at, last_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11)
RETURNING ` + entryColumns

// Record writes a try to send a, made at the time at: sent when cause is nil, failed with cause otherwise. A
// try of an alert that was sent before changes nothing and returns a zero Entry.
func (s *Store) Record(ctx context.Context, a Alert, cause error, at time.Time) (Entry, error) {
	status, reason := StatusSent, ""
	if cause != nil {
		status, reason = StatusFailed, truncate(cause.Error(), maxError)
	}

	query := recordSQL
	if a.Rule == RuleTest {
		query = testSQL
	}

	rows, err := s.pool.Query(ctx, query, a.Rule, a.Gateway, a.Subject, a.RealModel, a.Threshold, a.Month,
		a.Channel, status, reason, a.Text(), at.UTC())
	if err != nil {
		return Entry{}, fmt.Errorf("alerts: record: %w", err)
	}

	e, err := pgx.CollectOneRow(rows, scanEntry)

	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Entry{}, nil
	case err != nil:
		return Entry{}, fmt.Errorf("alerts: record: %w", err)
	}

	return e, nil
}

// List returns the newest limit entries, the latest try first.
func (s *Store) List(ctx context.Context, limit int) ([]Entry, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+entryColumns+` FROM alert ORDER BY last_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("alerts: list: %w", err)
	}

	list, err := pgx.CollectRows(rows, scanEntry)
	if err != nil {
		return nil, fmt.Errorf("alerts: list: %w", err)
	}

	return list, nil
}

// Prune deletes the alerts and test messages whose latest try came earlier than the time before,
// and returns how many it deleted.
func (s *Store) Prune(ctx context.Context, before time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM alert WHERE last_at < $1`, before.UTC())
	if err != nil {
		return 0, fmt.Errorf("alerts: prune: %w", err)
	}

	return tag.RowsAffected(), nil
}

func scanEntry(r pgx.CollectableRow) (Entry, error) {
	var e Entry

	err := r.Scan(&e.ID, &e.Rule, &e.Gateway, &e.Subject, &e.RealModel, &e.Threshold, &e.Month, &e.Channel,
		&e.Status, &e.Attempts, &e.Error, &e.Message, &e.FirstAt, &e.LastAt)
	e.Month, e.FirstAt, e.LastAt = e.Month.UTC(), e.FirstAt.UTC(), e.LastAt.UTC()

	return e, err
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}

	return string(r[:n])
}

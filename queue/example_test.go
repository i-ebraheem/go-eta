package queue_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/queue"
	"github.com/i-ebraheem/go-eta/receipt"
)

// sqlStore is a queue.Store and queue.Claimer over one table with database/sql,
// so several processes may work on it. It works with a pool of one connection:
// every method finishes its statement before returning.
//
//	CREATE TABLE eta_rows (
//	  id TEXT PRIMARY KEY, seq INTEGER NOT NULL, status TEXT NOT NULL,
//	  body BLOB, attempts INTEGER NOT NULL, next_attempt INTEGER NOT NULL,
//	  uuid TEXT NOT NULL, long_id TEXT NOT NULL, submission_uuid TEXT NOT NULL,
//	  errors TEXT NOT NULL, checked_at INTEGER NOT NULL,
//	  saved_at INTEGER NOT NULL DEFAULT 0,
//	  cancel_phase TEXT NOT NULL, reject_phase TEXT NOT NULL,
//	  claim_owner TEXT NOT NULL, claim_until INTEGER NOT NULL)
type sqlStore struct{ db *sql.DB }

const columns = `id, status, body, attempts, next_attempt, uuid, long_id, submission_uuid`

func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func (s sqlStore) rows(ctx context.Context, query string, args ...any) ([]queue.Item, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []queue.Item
	for rows.Next() {
		var it queue.Item
		var next int64
		if err := rows.Scan(&it.ID, &it.Status, &it.Body, &it.Attempts, &next, &it.UUID, &it.LongID, &it.SubmissionUUID); err != nil {
			return nil, err
		}
		if next != 0 {
			it.NextAttempt = time.UnixMilli(next)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// Due is for receipts (queue.Runner.Ordered): rows not yet due and rows claimed
// by others are included, in chain order. For invoices add
// "AND next_attempt <= ?".
func (s sqlStore) Due(ctx context.Context, limit int) ([]queue.Item, error) {
	return s.rows(ctx, `SELECT `+columns+` FROM eta_rows WHERE status = 'pending' ORDER BY seq LIMIT ?`, limit)
}

// ToPoll also watches valid rows for three days, in case ETA rejects them, and
// for as long as a cancellation or rejection is open. Rows not yet due are left
// out and the rest take turns by saved_at, which a failed check renews too:
// checked_at alone would keep failing rows ahead of all others.
func (s sqlStore) ToPoll(ctx context.Context, limit int) ([]queue.Item, error) {
	now := time.Now()
	since := millis(now.Add(-72 * time.Hour))
	return s.rows(ctx, `SELECT `+columns+` FROM eta_rows
		WHERE next_attempt <= ? AND (status = 'submitted' OR (status = 'valid'
			AND (checked_at > ? OR cancel_phase = 'requested' OR reject_phase = 'requested')))
		ORDER BY saved_at LIMIT ?`, millis(now), since, limit)
}

// Claim takes a pending row that no one else holds. The UPDATE is what makes it
// atomic. Every process must use the same clock.
func (s sqlStore) Claim(ctx context.Context, id, owner string, until time.Time) (queue.Item, bool, error) {
	_, err := s.db.ExecContext(ctx, `UPDATE eta_rows SET claim_owner = ?, claim_until = ?
		WHERE id = ? AND status = 'pending' AND (claim_owner IN ('', ?) OR claim_until <= ?)`,
		owner, millis(until), id, owner, millis(time.Now()))
	if err != nil {
		return queue.Item{}, false, err
	}
	rows, err := s.rows(ctx, `SELECT `+columns+` FROM eta_rows
		WHERE id = ? AND status = 'pending' AND claim_owner = ?`, id, owner)
	if err != nil || len(rows) == 0 {
		return queue.Item{}, false, err
	}
	return rows[0], true, nil
}

func (s sqlStore) Release(ctx context.Context, id, owner string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE eta_rows SET claim_owner = '', claim_until = 0
		WHERE id = ? AND claim_owner = ?`, id, owner)
	return err
}

// Save writes a claimed row only while the claim is still the Update's Owner.
// Without an Owner it comes from polling and leaves pending rows alone.
func (s sqlStore) Save(ctx context.Context, id string, u queue.Update) error {
	problems, err := json.Marshal(u.Errors)
	if err != nil {
		return err
	}
	var body, checked, cancel, reject any // NULL keeps the stored value
	if len(u.Body) > 0 {
		body = u.Body
	}
	if u.Checked {
		checked = millis(u.At)
		cancel, reject = string(u.Cancellation.Phase), string(u.Rejection.Phase)
	}
	owner := u.Owner
	if u.ClaimUntil.IsZero() {
		owner = "" // the claim ends with this write
	}
	result, err := s.db.ExecContext(ctx, `UPDATE eta_rows SET status = ?, attempts = ?, next_attempt = ?, errors = ?,
		body = COALESCE(?, body), checked_at = COALESCE(?, checked_at),
		uuid = COALESCE(NULLIF(?, ''), uuid), long_id = COALESCE(NULLIF(?, ''), long_id),
		submission_uuid = COALESCE(NULLIF(?, ''), submission_uuid),
		cancel_phase = COALESCE(?, cancel_phase), reject_phase = COALESCE(?, reject_phase),
		claim_owner = ?, claim_until = ?, saved_at = ?
		WHERE id = ? AND (claim_owner = ? AND ? <> '' OR ? = '' AND status <> 'pending')`,
		string(u.Status), u.Attempts, millis(u.NextAttempt), string(problems),
		body, checked, u.UUID, u.LongID, u.SubmissionUUID, cancel, reject,
		owner, millis(u.ClaimUntil), millis(u.At), id, u.Owner, u.Owner, u.Owner)
	if err != nil || u.Owner == "" {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		err = queue.ErrClaimLost
	}
	return err
}

// Send stored receipts on a schedule. It needs a database and ETA, so it is
// compiled but not run.
func Example() {
	var db *sql.DB // the application's database
	var client *eta.Client

	runner := &queue.Runner{
		Store:     sqlStore{db},
		Transport: receipt.Transport{Client: client},
		Ordered:   true,
	}
	for range time.Tick(time.Minute) {
		report, err := runner.RunOnce(context.Background())
		if err != nil {
			log.Print(err) // the store failed
		}
		for _, failure := range report.Failures {
			log.Print(failure) // ETA or the network; the rows are put off
		}
	}
}

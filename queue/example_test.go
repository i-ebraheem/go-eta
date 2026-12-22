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

// sqlStore is a queue.Store over one table with database/sql. It works with a
// pool of one connection: every method finishes its statement before returning.
//
//	CREATE TABLE eta_rows (
//	  id TEXT PRIMARY KEY, seq INTEGER NOT NULL, status TEXT NOT NULL,
//	  body BLOB, attempts INTEGER NOT NULL, next_attempt INTEGER NOT NULL,
//	  uuid TEXT NOT NULL, long_id TEXT NOT NULL, submission_uuid TEXT NOT NULL,
//	  errors TEXT NOT NULL, checked_at INTEGER NOT NULL)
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

// Due is for receipts (queue.Runner.Ordered): rows not yet due are included, in
// chain order. For invoices add "AND next_attempt <= ?".
func (s sqlStore) Due(ctx context.Context, limit int) ([]queue.Item, error) {
	return s.rows(ctx, `SELECT `+columns+` FROM eta_rows WHERE status = 'pending' ORDER BY seq LIMIT ?`, limit)
}

// ToPoll also watches valid rows for three days, in case ETA rejects them.
func (s sqlStore) ToPoll(ctx context.Context, limit int) ([]queue.Item, error) {
	since := millis(time.Now().Add(-72 * time.Hour))
	return s.rows(ctx, `SELECT `+columns+` FROM eta_rows
		WHERE status = 'submitted' OR (status = 'valid' AND checked_at > ?)
		ORDER BY checked_at LIMIT ?`, since, limit)
}

func (s sqlStore) Save(ctx context.Context, id string, u queue.Update) error {
	problems, err := json.Marshal(u.Errors)
	if err != nil {
		return err
	}
	var body, checked any // NULL keeps the stored value
	if len(u.Body) > 0 {
		body = u.Body
	}
	if u.Checked {
		checked = millis(u.At)
	}
	_, err = s.db.ExecContext(ctx, `UPDATE eta_rows SET status = ?, attempts = ?, next_attempt = ?, errors = ?,
		body = COALESCE(?, body), checked_at = COALESCE(?, checked_at),
		uuid = COALESCE(NULLIF(?, ''), uuid), long_id = COALESCE(NULLIF(?, ''), long_id),
		submission_uuid = COALESCE(NULLIF(?, ''), submission_uuid) WHERE id = ?`,
		string(u.Status), u.Attempts, millis(u.NextAttempt), string(problems),
		body, checked, u.UUID, u.LongID, u.SubmissionUUID, id)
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

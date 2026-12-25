package queue_test

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta/queue"
)

// The module has no SQLite driver, so the example store's SQL is run through
// Python's, one process per statement.
const sqliteScript = `
import base64, json, sqlite3, sys
query, args = json.load(sys.stdin)
args = [base64.b64decode(a["b"]) if isinstance(a, dict) else a for a in args]
db = sqlite3.connect(sys.argv[1], isolation_level=None)
cur = db.execute(query, args)
rows = [[{"b": base64.b64encode(v).decode()} if isinstance(v, bytes) else v for v in r] for r in cur.fetchall()]
json.dump({"cols": [d[0] for d in cur.description or []], "rows": rows, "changes": cur.rowcount}, sys.stdout)
`

type sqliteConn struct{ python, path string }

func (c sqliteConn) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (c sqliteConn) Driver() driver.Driver                        { return nil }
func (c sqliteConn) Close() error                                 { return nil }
func (c sqliteConn) Begin() (driver.Tx, error)                    { return nil, errors.ErrUnsupported }
func (c sqliteConn) Prepare(string) (driver.Stmt, error)          { return nil, errors.ErrUnsupported }

func (c sqliteConn) run(ctx context.Context, query string, args []driver.NamedValue) (*sqliteRows, error) {
	values := []any{}
	for _, a := range args {
		if b, ok := a.Value.([]byte); ok {
			values = append(values, map[string]string{"b": base64.StdEncoding.EncodeToString(b)})
		} else {
			values = append(values, a.Value)
		}
	}
	in, err := json.Marshal([]any{query, values})
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, c.python, "-I", "-c", sqliteScript, c.path)
	var errs bytes.Buffer
	cmd.Stdin, cmd.Stderr = bytes.NewReader(in), &errs
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New(errs.String())
	}
	var r sqliteRows
	d := json.NewDecoder(bytes.NewReader(out))
	d.UseNumber()
	return &r, d.Decode(&r)
}

func (c sqliteConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return c.run(ctx, query, args)
}

func (c sqliteConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	r, err := c.run(ctx, query, args)
	if err != nil {
		return nil, err
	}
	return driver.RowsAffected(r.Changes), nil
}

type sqliteRows struct {
	Cols    []string
	Rows    [][]any
	Changes int64
}

func (r *sqliteRows) Columns() []string { return r.Cols }
func (r *sqliteRows) Close() error      { return nil }

func (r *sqliteRows) Next(dest []driver.Value) error {
	if len(r.Rows) == 0 {
		return io.EOF
	}
	for i, v := range r.Rows[0] {
		var err error
		switch x := v.(type) {
		case json.Number:
			dest[i], err = x.Int64()
		case map[string]any:
			dest[i], err = base64.StdEncoding.DecodeString(x["b"].(string))
		default:
			dest[i] = x
		}
		if err != nil {
			return err
		}
	}
	r.Rows = r.Rows[1:]
	return nil
}

// exampleTable is a database holding the table sqlStore's comment declares,
// with the given submitted rows.
func exampleTable(t *testing.T, ids ...string) *sql.DB {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	source, err := os.ReadFile("example_test.go")
	if err != nil {
		t.Fatal(err)
	}
	schema := regexp.MustCompile(`(?m)^//\tCREATE TABLE.*\r?\n(//\t .*\r?\n)*`).FindString(string(source))
	if schema == "" {
		t.Fatal("no schema in example_test.go")
	}
	db := sql.OpenDB(sqliteConn{python, filepath.Join(t.TempDir(), "eta.db")})
	t.Cleanup(func() { db.Close() })
	exec := func(query string, args ...any) {
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(strings.ReplaceAll(schema, "//", ""))
	for i, id := range ids {
		exec(`INSERT INTO eta_rows (id, seq, status, attempts, next_attempt, uuid, long_id,
			submission_uuid, errors, checked_at, cancel_phase, reject_phase, claim_owner, claim_until)
			VALUES (?, ?, 'submitted', 1, 0, ?, '', '', 'null', 0, '', '', '', 0)`, id, i, "uuid-"+id)
	}
	return db
}

// failing is a transport whose status check fails for the rows named in it.
type failing struct {
	broken string
	asked  map[string]int
}

func (f failing) Submit(context.Context, []queue.Item) ([]queue.Result, error) { return nil, nil }

func (f failing) Status(_ context.Context, it queue.Item) (queue.State, error) {
	f.asked[it.ID]++
	if strings.Contains(f.broken, it.ID) {
		return queue.State{}, errors.New("broken")
	}
	return queue.State{Status: queue.Valid}, nil
}

// Rows whose check keeps failing and is due again at once must not keep the
// others from being asked about.
func TestExampleStoreTakesTurns(t *testing.T) {
	store := sqlStore{exampleTable(t, "a", "b", "c")}
	transport := failing{"ab", map[string]int{}}
	runner := &queue.Runner{Store: store, Transport: transport, PollLimit: 2,
		StatusInterval: -1, RetryDelay: time.Nanosecond}
	for range 3 {
		if _, err := runner.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if transport.asked["c"] == 0 {
		t.Errorf("the third row was never asked about: %v", transport.asked)
	}
}

// Rows put off to later must not fill the limit.
func TestExampleStoreSkipsRowsNotDue(t *testing.T) {
	ctx := context.Background()
	db := exampleTable(t, "a", "b", "c")
	store := sqlStore{db}
	if _, err := db.Exec(`UPDATE eta_rows SET status = 'pending' WHERE id = 'c'`); err != nil {
		t.Fatal(err)
	}
	transport := failing{"ab", map[string]int{}}
	runner := &queue.Runner{Store: store, Transport: transport, PollLimit: 2, StatusInterval: -1,
		Prepare: func(context.Context, queue.Item) ([]byte, error) { return nil, queue.Hold(errors.New("not yet")) }}
	if _, err := runner.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	// c is submitted after the other two were last saved.
	until := time.Now().Add(time.Minute)
	if _, ok, err := store.Claim(ctx, "c", "me", until); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := store.Save(ctx, "c", queue.Update{Status: queue.Submitted, Attempts: 1, Owner: "me", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if transport.asked["c"] != 1 || transport.asked["a"] != 1 {
		t.Errorf("asked %v", transport.asked)
	}
}

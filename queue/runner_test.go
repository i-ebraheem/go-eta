package queue_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/queue"
)

var now = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

// store keeps rows in memory and checks that the runner never calls it while
// a request is in flight.
type store struct {
	t       *testing.T
	rows    []*queue.Item
	errs    map[string][]eta.FieldError
	log     []string // "save <id>" and transport calls, in order
	flying  *bool
	saveErr error
}

func (s *store) idle() {
	if *s.flying {
		s.t.Error("store called during a request")
	}
}

func (s *store) row(id string) *queue.Item {
	for _, r := range s.rows {
		if r.ID == id {
			return r
		}
	}
	s.t.Fatalf("no row %s", id)
	return nil
}

func (s *store) Due(_ context.Context, n int) (out []queue.Item, _ error) {
	s.idle()
	for _, r := range s.rows {
		if r.Status == queue.Pending && len(out) < n {
			out = append(out, *r)
		}
	}
	return out, nil
}

func (s *store) ToPoll(context.Context, int) (out []queue.Item, _ error) {
	s.idle()
	for _, r := range s.rows {
		if r.Status != queue.Pending && r.Status != queue.Invalid {
			out = append(out, *r)
		}
	}
	return out, nil
}

func (s *store) Save(ctx context.Context, id string, u queue.Update) error {
	s.idle()
	if s.saveErr != nil {
		return s.saveErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	r := s.row(id)
	r.Status, r.Attempts, r.NextAttempt = u.Status, u.Attempts, u.NextAttempt
	s.errs[id] = u.Errors
	if len(u.Body) > 0 {
		r.Body = bytes.Clone(u.Body)
	}
	if u.UUID != "" {
		r.UUID = u.UUID
	}
	s.log = append(s.log, "save "+id)
	return nil
}

// transport accepts everything unless a hook says otherwise.
type transport struct {
	s      *store
	calls  [][]string // item IDs per submission
	bodies []string
	submit func(items []queue.Item) ([]queue.Result, error)
	status func(queue.Item) (queue.State, error)
}

func ids(items []queue.Item) (out []string) {
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

func accept(items []queue.Item) (out []queue.Result, _ error) {
	for _, it := range items {
		out = append(out, queue.Result{ID: it.ID, Accepted: true, UUID: "U" + it.ID})
	}
	return out, nil
}

func (tr *transport) Submit(_ context.Context, items []queue.Item) ([]queue.Result, error) {
	*tr.s.flying = true
	defer func() { *tr.s.flying = false }()
	tr.calls = append(tr.calls, ids(items))
	tr.s.log = append(tr.s.log, "submit "+strings.Join(ids(items), ","))
	for _, it := range items {
		tr.bodies = append(tr.bodies, string(it.Body))
	}
	if tr.submit != nil {
		return tr.submit(items)
	}
	return accept(items)
}

func (tr *transport) Status(_ context.Context, it queue.Item) (queue.State, error) {
	tr.s.log = append(tr.s.log, "status "+it.ID)
	if tr.status != nil {
		return tr.status(it)
	}
	return queue.State{Status: queue.Valid}, nil
}

type lookupTransport struct {
	*transport
	looked []string
	lookup func(queue.Item) (queue.State, error)
}

func (tr *lookupTransport) Lookup(_ context.Context, it queue.Item) (queue.State, error) {
	tr.looked = append(tr.looked, it.ID)
	tr.s.log = append(tr.s.log, "lookup "+it.ID)
	return tr.lookup(it)
}

// setup makes n pending rows whose bodies are already built.
func setup(t *testing.T, n int, ordered bool) (*store, *transport, *queue.Runner) {
	s := &store{t: t, errs: map[string][]eta.FieldError{}, flying: new(bool)}
	for i := range n {
		id := string(rune('a' + i))
		s.rows = append(s.rows, &queue.Item{ID: id, Status: queue.Pending, Body: []byte(`{"n":"` + id + `"}`)})
	}
	tr := &transport{s: s}
	r := &queue.Runner{Store: s, Transport: tr, Ordered: ordered, StatusInterval: -1, Now: func() time.Time { return now }}
	return s, tr, r
}

func run(t *testing.T, r *queue.Runner) queue.Report {
	t.Helper()
	report, err := r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func statuses(s *store) string {
	var out []string
	for _, r := range s.rows {
		out = append(out, string(r.Status))
	}
	return strings.Join(out, " ")
}

func want(t *testing.T, s *store, id string, status queue.Status, attempts int, delay time.Duration, code string) {
	t.Helper()
	r := s.row(id)
	got := time.Duration(0)
	if !r.NextAttempt.IsZero() {
		got = r.NextAttempt.Sub(now)
	}
	gotCode := ""
	if len(s.errs[id]) > 0 {
		gotCode = s.errs[id][0].Code
	}
	if r.Status != status || r.Attempts != attempts || got != delay || gotCode != code {
		t.Errorf("row %s: %s attempts=%d delay=%v code=%q; want %s %d %v %q", id, r.Status, r.Attempts, got, gotCode,
			status, attempts, delay, code)
	}
}

func both(t *testing.T, f func(t *testing.T, ordered bool)) {
	for name, ordered := range map[string]bool{"unordered": false, "ordered": true} {
		t.Run(name, func(t *testing.T) { f(t, ordered) })
	}
}

func apiErr(status int, after time.Duration) func([]queue.Item) ([]queue.Result, error) {
	return func([]queue.Item) ([]queue.Result, error) {
		return nil, &eta.APIError{Status: status, RetryAfter: after}
	}
}

func TestSubmitThenPoll(t *testing.T) {
	both(t, func(t *testing.T, ordered bool) {
		s, tr, r := setup(t, 3, ordered)
		report := run(t, r)
		if statuses(s) != "submitted submitted submitted" || len(tr.calls) != 1 || report.Sent != 3 {
			t.Fatalf("%s %v", statuses(s), tr.calls)
		}
		want(t, s, "a", queue.Submitted, 1, 30*time.Second, "")
		// the attempt is stored before the request
		if got := strings.Join(s.log[:4], ";"); got != "save a;save b;save c;submit a,b,c" {
			t.Errorf("order %s", got)
		}
		if len(report.Changes) != 3 || report.Changes[0] != (queue.Change{ID: "a", From: queue.Pending, To: queue.Submitted}) {
			t.Errorf("changes %+v", report.Changes)
		}
		r.Now = func() time.Time { return now.Add(time.Minute) }
		report = run(t, r)
		if statuses(s) != "valid valid valid" || report.Polled != 3 || len(tr.calls) != 1 {
			t.Errorf("%s %+v", statuses(s), report)
		}
		// later rejection is picked up while the store still offers the row
		tr.status = func(queue.Item) (queue.State, error) { return queue.State{Status: queue.Rejected}, nil }
		run(t, r)
		if statuses(s) != "rejected rejected rejected" {
			t.Errorf("%s", statuses(s))
		}
	})
}

func TestPollStates(t *testing.T) {
	s, tr, r := setup(t, 3, false)
	s.rows[0].Status, s.rows[1].Status, s.rows[2].Status = queue.Submitted, queue.Valid, queue.Cancelled
	answers := map[string]queue.Status{"a": "", "b": queue.Submitted, "c": queue.Valid} // c: cancellation declined
	tr.status = func(it queue.Item) (queue.State, error) { return queue.State{Status: answers[it.ID]}, nil }
	run(t, r)
	if statuses(s) != "submitted valid valid" {
		t.Errorf("%s", statuses(s))
	}
	want(t, s, "a", queue.Submitted, 0, 30*time.Second, "")
}

func TestLookupBeforeResending(t *testing.T) {
	both(t, func(t *testing.T, ordered bool) {
		s, tr, r := setup(t, 3, ordered)
		lt := &lookupTransport{transport: tr}
		r.Transport = lt
		arrived := map[string]bool{}
		// the answer is lost: ETA has a and b
		tr.submit = func([]queue.Item) ([]queue.Result, error) {
			arrived["a"], arrived["b"] = true, true
			return nil, errors.New("connection reset")
		}
		run(t, r)
		for _, id := range []string{"a", "b", "c"} {
			want(t, s, id, queue.Pending, 1, time.Minute, queue.CodeUnavailable)
		}
		if len(lt.looked) != 0 {
			t.Fatalf("looked up a first send: %v", lt.looked)
		}
		tr.submit = nil
		lt.lookup = func(it queue.Item) (queue.State, error) {
			if arrived[it.ID] {
				return queue.State{Status: queue.Submitted, UUID: "U" + it.ID}, nil
			}
			return queue.State{}, queue.ErrNotFound
		}
		r.Now = func() time.Time { return now.Add(2 * time.Minute) }
		run(t, r)
		if len(tr.calls) != 2 || !slices.Equal(tr.calls[1], []string{"c"}) || s.row("a").UUID != "Ua" {
			t.Fatalf("calls %v", tr.calls)
		}
		if tr.bodies[3] != tr.bodies[2] {
			t.Error("the resent body changed")
		}
	})
}

func TestFailedLookupNeverInvalidates(t *testing.T) {
	for _, tc := range []struct {
		err   error
		code  string
		delay time.Duration
	}{
		{errors.New("timeout"), queue.CodeLookupFailed, time.Minute},
		{&eta.APIError{Status: 400}, queue.CodeLookupFailed, 15 * time.Minute},
		{&eta.APIError{Status: 404}, queue.CodeAuth, 15 * time.Minute}, // not the Lookuper's ErrNotFound
		{&eta.APIError{Status: 500}, queue.CodeLookupFailed, time.Minute},
		{&eta.APIError{Status: 403}, queue.CodeAuth, 15 * time.Minute},
		{&eta.APIError{Status: 429, RetryAfter: time.Hour}, queue.CodeRateLimited, time.Hour},
	} {
		both(t, func(t *testing.T, ordered bool) {
			s, tr, r := setup(t, 3, ordered)
			s.rows[1].Attempts = 2
			r.Transport = &lookupTransport{transport: tr, lookup: func(queue.Item) (queue.State, error) { return queue.State{}, tc.err }}
			run(t, r)
			want(t, s, "b", queue.Pending, 2, tc.delay, tc.code)
			holds := tc.code == queue.CodeAuth || tc.code == queue.CodeRateLimited
			switch {
			case holds && !ordered: // nothing is sent; the others wait too
				want(t, s, "a", queue.Pending, 0, tc.delay, tc.code)
				want(t, s, "c", queue.Pending, 0, tc.delay, tc.code)
			case holds:
				if len(tr.calls) != 0 {
					t.Errorf("sent %v", tr.calls)
				}
			case ordered: // c must not overtake b
				if statuses(s) != "submitted pending pending" {
					t.Errorf("%v: %s", tc.err, statuses(s))
				}
			default:
				if statuses(s) != "submitted pending submitted" {
					t.Errorf("%v: %s", tc.err, statuses(s))
				}
			}
		})
	}
}

func TestOrderedStopsAtRowNotDue(t *testing.T) {
	both(t, func(t *testing.T, ordered bool) {
		s, _, r := setup(t, 3, ordered)
		s.rows[1].NextAttempt = now.Add(time.Hour)
		run(t, r)
		expect := "submitted pending submitted"
		if ordered {
			expect = "submitted pending pending"
		}
		if statuses(s) != expect {
			t.Errorf("%s", statuses(s))
		}
	})
}

func TestBadBatchIsResentOneByOne(t *testing.T) {
	for _, status := range []int{400, 413} {
		both(t, func(t *testing.T, ordered bool) {
			s, tr, r := setup(t, 3, ordered)
			tr.submit = func(items []queue.Item) ([]queue.Result, error) {
				if slices.Contains(ids(items), "b") {
					return nil, &eta.APIError{Status: status}
				}
				return accept(items)
			}
			run(t, r)
			if statuses(s) != "submitted invalid submitted" || len(tr.calls) != 4 {
				t.Fatalf("%s %v", statuses(s), tr.calls)
			}
			want(t, s, "b", queue.Invalid, 0, 0, queue.CodeRefused)
		})
	}
}

func TestSubmissionFailures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fail     func([]queue.Item) ([]queue.Result, error)
		attempts int
		delay    time.Duration
		code     string
		// unordered: whether the second batch is still tried, and its delay
		goesOn bool
		held   time.Duration
	}{
		{"401", apiErr(401, 0), 0, 15 * time.Minute, queue.CodeAuth, false, 15 * time.Minute},
		{"403", apiErr(403, 0), 0, 15 * time.Minute, queue.CodeAuth, false, 15 * time.Minute},
		{"404", apiErr(404, 0), 0, 15 * time.Minute, queue.CodeAuth, false, 15 * time.Minute},
		{"token refused", func([]queue.Item) ([]queue.Result, error) {
			return nil, &eta.APIError{Status: 400, Token: true}
		}, 0, 15 * time.Minute, queue.CodeAuth, false, 15 * time.Minute},
		{"429", apiErr(429, 0), 0, time.Minute, queue.CodeRateLimited, false, time.Minute},
		{"429 retry-after", apiErr(429, 5*time.Minute), 0, 5 * time.Minute, queue.CodeRateLimited, false, 5 * time.Minute},
		{"503", apiErr(503, 0), 1, time.Minute, queue.CodeRateLimited, false, time.Minute},
		{"duplicate", apiErr(422, 10*time.Minute), 1, 10 * time.Minute, queue.CodeDuplicate, true, 10 * time.Minute},
		{"500", apiErr(500, 0), 1, time.Minute, queue.CodeUnavailable, false, 0},
		{"500 retry-after", apiErr(500, time.Hour), 1, time.Hour, queue.CodeUnavailable, false, 0},
		{"network", func([]queue.Item) ([]queue.Result, error) { return nil, errors.New("reset") }, 1, time.Minute, queue.CodeUnavailable, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			both(t, func(t *testing.T, ordered bool) {
				s, tr, r := setup(t, 3, ordered)
				r.Limits.Count = 1
				tr.submit = tc.fail
				report := run(t, r)
				want(t, s, "a", queue.Pending, tc.attempts, tc.delay, tc.code)
				if statuses(s) != "pending pending pending" || len(report.Failures) == 0 {
					t.Errorf("%s %v", statuses(s), report.Failures)
				}
				switch {
				case ordered:
					if len(tr.calls) != 1 || s.row("b").Attempts != 0 {
						t.Errorf("overtaken: %v", tr.calls)
					}
				case tc.goesOn:
					if len(tr.calls) != 3 {
						t.Errorf("calls %v", tr.calls)
					}
				case tc.held > 0:
					want(t, s, "c", queue.Pending, 0, tc.held, tc.code)
				default:
					want(t, s, "c", queue.Pending, 0, 0, "")
				}
			})
		})
	}
}

func TestBackoffIsExponentialAndCapped(t *testing.T) {
	s, tr, r := setup(t, 1, false)
	tr.submit = apiErr(500, 0)
	for i, d := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute,
		16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour} {
		s.rows[0].NextAttempt = time.Time{}
		run(t, r)
		want(t, s, "a", queue.Pending, i+1, d, queue.CodeUnavailable)
	}
}

func TestRowsMissingFromAnswerAndRefused(t *testing.T) {
	both(t, func(t *testing.T, ordered bool) {
		s, tr, r := setup(t, 4, ordered)
		r.Limits.Count = 3
		tr.submit = func(items []queue.Item) ([]queue.Result, error) {
			if items[0].ID != "a" {
				return accept(items)
			}
			return []queue.Result{{ID: "a", Errors: []eta.FieldError{{Code: "CF001", Field: "x"}}}, {ID: "c", Accepted: true, UUID: "Uc"}}, nil
		}
		run(t, r)
		want(t, s, "a", queue.Invalid, 1, 0, "CF001")
		want(t, s, "b", queue.Pending, 1, time.Minute, queue.CodeMissing)
		expect := "invalid pending submitted submitted"
		if ordered {
			expect = "invalid pending submitted pending"
		}
		if statuses(s) != expect {
			t.Errorf("%s", statuses(s))
		}
	})
}

func TestLimitsByCountAndBytes(t *testing.T) {
	both(t, func(t *testing.T, ordered bool) {
		s, tr, r := setup(t, 5, ordered)
		for _, row := range s.rows {
			row.Body = bytes.Repeat([]byte("x"), 10)
		}
		r.Limits = queue.Limits{Count: 100, Bytes: 16 + 10 + 1 + 10, Envelope: 16} // exactly two
		s.rows[2].Body = bytes.Repeat([]byte("x"), 22)                             // one byte over on its own
		run(t, r)
		want(t, s, "c", queue.Invalid, 0, 0, queue.CodeTooLarge)
		if len(tr.calls) != 2 || len(tr.calls[0]) != 2 || len(tr.calls[1]) != 2 {
			t.Errorf("calls %v", tr.calls)
		}
		s, tr, r = setup(t, 5, ordered)
		r.Limits.Count = 2
		run(t, r)
		if len(tr.calls) != 3 || len(tr.calls[2]) != 1 || statuses(s) != "submitted submitted submitted submitted submitted" {
			t.Errorf("calls %v", tr.calls)
		}
	})
}

func TestPrepare(t *testing.T) {
	both(t, func(t *testing.T, ordered bool) {
		s, tr, r := setup(t, 4, ordered)
		for _, row := range s.rows[:3] {
			row.Body = nil
		}
		var prepared []string
		r.Prepare = func(_ context.Context, it queue.Item) ([]byte, error) {
			prepared = append(prepared, it.ID)
			switch it.ID {
			case "a":
				return nil, eta.FieldErrors{{Field: "lines", Code: "required"}}
			case "c":
				return nil, errors.New("token unplugged")
			}
			return []byte(`{"built":"` + it.ID + `"}`), nil
		}
		tr.submit = apiErr(500, 0)
		run(t, r)
		want(t, s, "a", queue.Invalid, 0, 0, "required")
		want(t, s, "c", queue.Pending, 0, 15*time.Minute, queue.CodePrepare)
		if string(s.row("b").Body) != `{"built":"b"}` {
			t.Errorf("body not saved: %s", s.row("b").Body)
		}
		// d has its body and is sent only if it may pass c
		if sent := slices.Concat(tr.calls...); ordered != !slices.Contains(sent, "d") {
			t.Errorf("sent %v", sent)
		}
		// a retry sends the stored bytes and never builds again
		tr.submit, prepared = nil, nil
		s.row("b").NextAttempt = time.Time{}
		run(t, r)
		if slices.Contains(prepared, "b") || tr.bodies[len(tr.bodies)-1] == "" || s.row("b").Status != queue.Submitted {
			t.Errorf("prepared again: %v %s", prepared, statuses(s))
		}
		if !slices.Contains(tr.bodies[1:], `{"built":"b"}`) {
			t.Errorf("bodies %q", tr.bodies)
		}
	})
}

func TestPollFailures(t *testing.T) {
	for _, tc := range []struct {
		err   error
		delay time.Duration
		code  string
		all   bool
	}{
		{&eta.APIError{Status: 429}, time.Minute, queue.CodeRateLimited, true},
		{&eta.APIError{Status: 401}, 15 * time.Minute, queue.CodeAuth, true},
		{&eta.APIError{Status: 404}, time.Minute, queue.CodeStatusFailed, false},
		{&eta.APIError{Status: 500}, time.Minute, queue.CodeStatusFailed, false},
		{errors.New("reset"), time.Minute, queue.CodeStatusFailed, false},
	} {
		s, tr, r := setup(t, 3, false)
		for _, row := range s.rows {
			row.Status = queue.Submitted
		}
		calls := 0
		tr.status = func(queue.Item) (queue.State, error) { calls++; return queue.State{}, tc.err }
		run(t, r)
		for _, id := range []string{"a", "b", "c"} {
			want(t, s, id, queue.Submitted, 0, tc.delay, tc.code)
		}
		if tc.all != (calls == 1) {
			t.Errorf("%v: %d calls", tc.err, calls)
		}
		run(t, r) // not due again
		if tc.all != (calls == 1) || calls > 3 {
			t.Errorf("%v: polled before the retry time", tc.err)
		}
	}
}

func TestPollLimitAndPacing(t *testing.T) {
	s, _, r := setup(t, 4, false)
	for _, row := range s.rows {
		row.Status = queue.Submitted
	}
	r.PollLimit, r.StatusInterval = 3, 30*time.Millisecond
	began := time.Now()
	if report := run(t, r); report.Polled != 3 {
		t.Errorf("polled %d", report.Polled)
	}
	if time.Since(began) < 60*time.Millisecond {
		t.Error("status calls were not paced")
	}
	r.StatusInterval = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := r.RunOnce(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("cancelled pacing: %v", err)
	}
}

func TestOneRunAtATime(t *testing.T) {
	_, tr, r := setup(t, 1, false)
	inside, release := make(chan struct{}), make(chan struct{})
	tr.submit = func(items []queue.Item) ([]queue.Result, error) {
		close(inside)
		<-release
		return accept(items)
	}
	done := make(chan error)
	go func() { _, err := r.RunOnce(context.Background()); done <- err }()
	<-inside
	if _, err := r.RunOnce(context.Background()); !errors.Is(err, queue.ErrBusy) {
		t.Errorf("concurrent run: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestStoreFailureAndCancellation(t *testing.T) {
	s, tr, r := setup(t, 2, false)
	s.saveErr = errors.New("database is locked")
	if _, err := r.RunOnce(context.Background()); !errors.Is(err, s.saveErr) || len(tr.calls) != 0 {
		t.Errorf("sent without recording the attempt: %v %v", err, tr.calls)
	}

	// cancelled during the request: the recorded attempt leads to a lookup
	s, tr, r = setup(t, 2, false)
	ctx, cancel := context.WithCancel(context.Background())
	tr.submit = func([]queue.Item) ([]queue.Result, error) { cancel(); return nil, ctx.Err() }
	if _, err := r.RunOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
	want(t, s, "a", queue.Pending, 1, 0, "")

	// an answer that did arrive is stored even though the context ended
	s, tr, r = setup(t, 2, false)
	ctx, cancel = context.WithCancel(context.Background())
	tr.submit = func(items []queue.Item) ([]queue.Result, error) { cancel(); return accept(items) }
	if _, err := r.RunOnce(ctx); !errors.Is(err, context.Canceled) || statuses(s) != "submitted submitted" {
		t.Errorf("%v %s", err, statuses(s))
	}
}

// A refusal of a row that was sent before is checked against ETA first.
func TestRefusalAfterEarlierSendIsLookedUp(t *testing.T) {
	refusals := map[string]func([]queue.Item) ([]queue.Result, error){
		"in the answer": func(items []queue.Item) ([]queue.Result, error) {
			return []queue.Result{{ID: items[0].ID, Errors: []eta.FieldError{{Code: "CF001"}}}}, nil
		},
		"400 alone": apiErr(400, 0),
		"413 alone": apiErr(413, 0),
	}
	for name, refusal := range refusals {
		code := "CF001"
		if name != "in the answer" {
			code = queue.CodeRefused
		}
		for _, tc := range []struct {
			outcome string
			err     error
		}{{"found", nil}, {"absent", queue.ErrNotFound}, {"unknown", errors.New("timeout")}} {
			t.Run(name+"/"+tc.outcome, func(t *testing.T) {
				both(t, func(t *testing.T, ordered bool) {
					s, tr, r := setup(t, 1, ordered)
					s.rows[0].Attempts = 1
					tr.submit = refusal
					looked := 0
					r.Transport = &lookupTransport{transport: tr, lookup: func(queue.Item) (queue.State, error) {
						if looked++; looked == 1 {
							return queue.State{}, queue.ErrNotFound // before resending
						}
						return queue.State{Status: queue.Valid, UUID: "Ua"}, tc.err
					}}
					run(t, r)
					// A 400 or 413 did not deliver, so it is not counted.
					counted := 1
					if name == "in the answer" {
						counted = 2
					}
					switch tc.outcome {
					case "found":
						want(t, s, "a", queue.Valid, counted, 0, "")
					case "absent":
						want(t, s, "a", queue.Invalid, counted, 0, code)
					default:
						want(t, s, "a", queue.Pending, 2, time.Minute, queue.CodeLookupFailed)
					}
					if looked != 2 {
						t.Errorf("%d lookups", looked)
					}
				})
			})
		}
	}
}

// refusing fails a request of several rows with err, refusing the row id itself
// as a transport does for one it left out of the request. Alone, a row goes
// through.
func refusing(id string, err error) func([]queue.Item) ([]queue.Result, error) {
	return func(items []queue.Item) ([]queue.Result, error) {
		if len(items) > 1 && slices.Contains(ids(items), id) {
			return []queue.Result{{ID: id, Errors: []eta.FieldError{{Code: "dup"}}}}, err
		}
		return accept(items)
	}
}

func TestRefusedRowsOfAFailedRequest(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		attempts int
		delay    time.Duration
		code     string
	}{
		{"500", &eta.APIError{Status: 500}, 1, time.Minute, queue.CodeUnavailable},
		{"network", errors.New("reset"), 1, time.Minute, queue.CodeUnavailable},
		{"429", &eta.APIError{Status: 429}, 0, time.Minute, queue.CodeRateLimited},
	} {
		t.Run(tc.name, func(t *testing.T) {
			both(t, func(t *testing.T, ordered bool) {
				s, tr, r := setup(t, 3, ordered)
				tr.submit = refusing("b", tc.err)
				report := run(t, r)
				want(t, s, "b", queue.Invalid, 0, 0, "dup")
				want(t, s, "a", queue.Pending, tc.attempts, tc.delay, tc.code)
				want(t, s, "c", queue.Pending, tc.attempts, tc.delay, tc.code)
				if report.Sent != 2 || report.Deferred != 2 || len(report.Changes) != 1 || len(tr.calls) != 1 {
					t.Errorf("%+v %v", report, tr.calls)
				}
			})
		})
	}
}

// The rest of a refused batch is resent one by one, without the refused row;
// a single row left is refused itself.
func TestRefusedRowsOfABadBatch(t *testing.T) {
	for _, status := range []int{400, 413} {
		both(t, func(t *testing.T, ordered bool) {
			s, tr, r := setup(t, 3, ordered)
			tr.submit = refusing("b", &eta.APIError{Status: status})
			report := run(t, r)
			want(t, s, "b", queue.Invalid, 0, 0, "dup")
			if statuses(s) != "submitted invalid submitted" || len(tr.calls) != 3 || report.Sent != 4 {
				t.Errorf("%s %v %+v", statuses(s), tr.calls, report)
			}

			s, tr, r = setup(t, 2, ordered)
			tr.submit = refusing("b", &eta.APIError{Status: status})
			report = run(t, r)
			want(t, s, "a", queue.Invalid, 0, 0, queue.CodeRefused)
			want(t, s, "b", queue.Invalid, 0, 0, "dup")
			if len(tr.calls) != 1 || report.Sent != 1 {
				t.Errorf("%v %+v", tr.calls, report)
			}
		})
	}
}

// A transport may refuse every row and still fail.
func TestEveryRowOfAFailedRequestRefused(t *testing.T) {
	for _, status := range []int{400, 500} {
		both(t, func(t *testing.T, ordered bool) {
			s, tr, r := setup(t, 2, ordered)
			tr.submit = func([]queue.Item) ([]queue.Result, error) {
				return []queue.Result{{ID: "a"}, {ID: "b"}}, &eta.APIError{Status: status}
			}
			report := run(t, r)
			want(t, s, "a", queue.Invalid, 0, 0, queue.CodeRejected)
			want(t, s, "b", queue.Invalid, 0, 0, queue.CodeRejected)
			if report.Sent != 0 || report.Deferred != 0 || len(report.Failures) != 1 {
				t.Errorf("%+v", report)
			}
		})
	}
}

// With an error, only results that refuse count.
func TestAcceptedResultsWithAnErrorAreIgnored(t *testing.T) {
	s, tr, r := setup(t, 2, false)
	tr.submit = func([]queue.Item) ([]queue.Result, error) {
		return []queue.Result{{ID: "a", Accepted: true, UUID: "Ua"}}, errors.New("reset")
	}
	run(t, r)
	want(t, s, "a", queue.Pending, 1, time.Minute, queue.CodeUnavailable)
	want(t, s, "b", queue.Pending, 1, time.Minute, queue.CodeUnavailable)
}

// A refused row that was sent before may be at ETA, so it is looked up.
func TestRefusedRowSentBeforeIsLookedUp(t *testing.T) {
	for _, status := range []int{400, 500} {
		for _, tc := range []struct {
			outcome string
			err     error
		}{{"found", nil}, {"absent", queue.ErrNotFound}, {"unknown", errors.New("timeout")}} {
			t.Run(fmt.Sprintf("%d/%s", status, tc.outcome), func(t *testing.T) {
				both(t, func(t *testing.T, ordered bool) {
					s, tr, r := setup(t, 3, ordered)
					s.rows[1].Attempts = 1
					tr.submit = refusing("b", &eta.APIError{Status: status})
					looked := 0
					r.Transport = &lookupTransport{transport: tr, lookup: func(queue.Item) (queue.State, error) {
						if looked++; looked == 1 {
							return queue.State{}, queue.ErrNotFound // before resending
						}
						return queue.State{Status: queue.Valid, UUID: "Ub"}, tc.err
					}}
					run(t, r)
					switch tc.outcome {
					case "found":
						want(t, s, "b", queue.Valid, 1, 0, "")
					case "absent":
						want(t, s, "b", queue.Invalid, 1, 0, "dup")
					default:
						want(t, s, "b", queue.Pending, 1, time.Minute, queue.CodeLookupFailed)
					}
					if looked != 2 {
						t.Errorf("%d lookups", looked)
					}
					if status != 400 {
						want(t, s, "c", queue.Pending, 1, time.Minute, queue.CodeUnavailable)
						return
					}
					// In Ordered, nothing overtakes a row left pending.
					calls, c := 3, queue.Submitted
					if ordered && tc.outcome == "unknown" {
						calls, c = 2, queue.Pending
					}
					if len(tr.calls) != calls || s.row("a").Status != queue.Submitted || s.row("c").Status != c {
						t.Errorf("%s %v", statuses(s), tr.calls)
					}
				})
			})
		}
	}
}

// A lookup of a refused row that ETA rate limits holds every row.
func TestRefusedRowLookupHoldsAll(t *testing.T) {
	for _, status := range []int{400, 500} {
		both(t, func(t *testing.T, ordered bool) {
			s, tr, r := setup(t, 4, ordered)
			r.Limits.Count = 3
			s.rows[1].Attempts = 1
			tr.submit = refusing("b", &eta.APIError{Status: status})
			looked := 0
			r.Transport = &lookupTransport{transport: tr, lookup: func(queue.Item) (queue.State, error) {
				if looked++; looked == 1 {
					return queue.State{}, queue.ErrNotFound
				}
				return queue.State{}, &eta.APIError{Status: 429, RetryAfter: time.Hour}
			}}
			run(t, r)
			attempts := 0
			if status == 500 {
				attempts = 1 // the request itself may have arrived
			}
			want(t, s, "a", queue.Pending, attempts, time.Hour, queue.CodeRateLimited)
			want(t, s, "b", queue.Pending, 1, time.Hour, queue.CodeRateLimited)
			want(t, s, "c", queue.Pending, attempts, time.Hour, queue.CodeRateLimited)
			held, code := time.Hour, queue.CodeRateLimited
			if ordered {
				held, code = 0, ""
			}
			want(t, s, "d", queue.Pending, 0, held, code)
			if len(tr.calls) != 1 {
				t.Errorf("%v", tr.calls)
			}
		})
	}
}

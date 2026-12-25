package queue_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/queue"
)

type tableRow struct {
	queue.Item
	owner  string
	until  time.Time
	errs   []eta.FieldError
	cancel queue.Request
	reject queue.Request
}

// table is a Claimer store that several runners may share.
type table struct {
	mu       sync.Mutex
	rows     []*tableRow
	clock    time.Time
	claims   []string // every claim taken
	released []string // claims given back by Release
	saveErr  func(id string, u queue.Update) error
}

func newTable(n int, body bool) *table {
	s := &table{clock: now}
	for i := range n {
		id := fmt.Sprintf("r%03d", i)
		row := &tableRow{Item: queue.Item{ID: id, Status: queue.Pending}}
		if body {
			row.Body = []byte(`{"n":"` + id + `"}`)
		}
		s.rows = append(s.rows, row)
	}
	return s
}

func (s *table) row(id string) *tableRow {
	for _, r := range s.rows {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func (s *table) now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clock
}

func (s *table) advance(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clock = s.clock.Add(d)
}

// steal gives a row's claim to another process.
func (s *table) steal(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.row(id).owner, s.row(id).until = "other", s.clock.Add(time.Hour)
}

// owners lists the rows that are claimed.
func (s *table) owners() (out []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rows {
		if r.owner != "" {
			out = append(out, r.ID)
		}
	}
	return out
}

func (s *table) list(limit int, ok func(queue.Status) bool) (out []queue.Item, _ error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rows {
		if ok(r.Status) && len(out) < limit {
			out = append(out, r.Item)
		}
	}
	return out, nil
}

func (s *table) Due(_ context.Context, n int) ([]queue.Item, error) {
	return s.list(n, func(x queue.Status) bool { return x == queue.Pending })
}

func (s *table) ToPoll(_ context.Context, n int) ([]queue.Item, error) {
	return s.list(n, func(x queue.Status) bool { return x != queue.Pending && x != queue.Invalid })
}

func (s *table) Claim(_ context.Context, id, owner string, until time.Time) (queue.Item, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.row(id)
	if r == nil || r.Status != queue.Pending || r.owner != "" && r.owner != owner && r.until.After(s.clock) {
		return queue.Item{}, false, nil
	}
	r.owner, r.until = owner, until
	s.claims = append(s.claims, id)
	return r.Item, true, nil
}

func (s *table) Release(ctx context.Context, id, owner string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if r := s.row(id); r.owner == owner {
		r.owner, r.until = "", time.Time{}
		s.released = append(s.released, id)
	}
	return nil
}

func (s *table) Save(ctx context.Context, id string, u queue.Update) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if s.saveErr != nil {
		if err := s.saveErr(id, u); err != nil {
			return err
		}
	}
	r := s.row(id)
	if u.Owner != "" && r.owner != u.Owner {
		return queue.ErrClaimLost
	}
	if u.Owner == "" && r.Status == queue.Pending {
		return errors.New("a pending row was saved without an owner")
	}
	r.Status, r.Attempts, r.NextAttempt, r.errs = u.Status, u.Attempts, u.NextAttempt, u.Errors
	if len(u.Body) > 0 {
		r.Body = bytes.Clone(u.Body)
	}
	if u.UUID != "" {
		r.UUID = u.UUID
	}
	if u.Checked {
		r.cancel, r.reject = u.Cancellation, u.Rejection
	}
	if u.Owner != "" {
		r.until = u.ClaimUntil
		if u.ClaimUntil.IsZero() {
			r.owner = ""
		}
	}
	return nil
}

func (s *table) statuses() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, r := range s.rows {
		out = append(out, string(r.Status))
	}
	return strings.Join(out, " ")
}

// authority is the ETA behind every runner: it remembers what arrived.
type authority struct {
	mu      sync.Mutex
	arrived []string // document IDs, in order of arrival
	// hook runs before a submission is taken; an error means it is not.
	hook   func([]queue.Item) error
	lookup func(queue.Item) (queue.State, error)
	looked []string
}

func (a *authority) has(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Contains(a.arrived, id)
}

func (a *authority) sent() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.arrived)
}

func (a *authority) Submit(_ context.Context, items []queue.Item) ([]queue.Result, error) {
	if a.hook != nil {
		if err := a.hook(items); err != nil {
			return nil, err
		}
	}
	runtime.Gosched()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.arrived = append(a.arrived, ids(items)...)
	return accept(items)
}

func (a *authority) Status(context.Context, queue.Item) (queue.State, error) {
	return queue.State{Status: queue.Valid}, nil
}

func (a *authority) Lookup(_ context.Context, it queue.Item) (queue.State, error) {
	a.mu.Lock()
	a.looked = append(a.looked, it.ID)
	a.mu.Unlock()
	if a.lookup != nil {
		return a.lookup(it)
	}
	if a.has(it.ID) {
		return queue.State{Status: queue.Submitted, UUID: "U" + it.ID}, nil
	}
	return queue.State{}, queue.ErrNotFound
}

func runnerOf(s *table, a *authority, ordered bool) *queue.Runner {
	return &queue.Runner{Store: s, Transport: a, Ordered: ordered, StatusInterval: -1, Now: s.now}
}

// once checks that the documents arrived are these, each once.
func once(t *testing.T, a *authority, ids ...string) {
	t.Helper()
	got := a.sent()
	slices.Sort(got)
	if !slices.Equal(got, ids) {
		t.Errorf("arrived %v, want %v", got, ids)
	}
}

func free(t *testing.T, s *table, except ...string) {
	t.Helper()
	if got := s.owners(); !slices.Equal(got, except) {
		t.Errorf("claimed %v, want %v", got, except)
	}
}

func TestTwoRunnersOverOneTable(t *testing.T) {
	both(t, func(t *testing.T, ordered bool) {
		for range 20 {
			const n = 60
			s, a := newTable(n, false), &authority{}
			for i := 0; i < n; i += 2 {
				s.rows[i].Body = []byte(`{}`)
			}
			var wg sync.WaitGroup
			start := make(chan struct{})
			for range 2 {
				r := runnerOf(s, a, ordered)
				r.Limits.Count, r.DueLimit, r.PollLimit = 3, 7, 2
				r.Prepare = func(context.Context, queue.Item) ([]byte, error) {
					runtime.Gosched()
					return []byte(`{}`), nil
				}
				wg.Go(func() {
					<-start
					for range 200 {
						if _, err := r.RunOnce(context.Background()); err != nil {
							t.Error(err)
							return
						}
						if len(a.sent()) >= n {
							return
						}
						runtime.Gosched()
					}
				})
			}
			close(start)
			wg.Wait()
			sent := a.sent()
			if ordered && !slices.IsSorted(sent) {
				t.Fatalf("overtaken: %v", sent)
			}
			slices.Sort(sent)
			if len(sent) != n || len(slices.Compact(sent)) != n {
				t.Fatalf("%d arrived", len(sent))
			}
			free(t, s)
		}
	})
}

func TestClaimLostBeforeSending(t *testing.T) {
	for _, tc := range []struct {
		stolen             string
		unordered, ordered []string
	}{
		{"r000", []string{"r001", "r002"}, nil},
		{"r001", []string{"r000", "r002"}, []string{"r000"}},
		{"r002", []string{"r000", "r001"}, []string{"r000", "r001"}},
	} {
		for _, limit := range []int{1, 100} {
			both(t, func(t *testing.T, ordered bool) {
				s, a := newTable(3, false), &authority{}
				r := runnerOf(s, a, ordered)
				r.Limits.Count = limit
				r.Prepare = func(_ context.Context, it queue.Item) ([]byte, error) {
					if it.ID == "r002" {
						s.steal(tc.stolen)
					}
					return []byte(`{}`), nil
				}
				report, err := r.RunOnce(context.Background())
				if err != nil || len(report.Failures) != 0 {
					t.Fatalf("%+v %v", report, err)
				}
				expect := tc.unordered
				if ordered {
					expect = tc.ordered
				}
				once(t, a, expect...)
				if report.Sent != len(expect) {
					t.Errorf("sent %d", report.Sent)
				}
				if row := s.row(tc.stolen); row.Attempts != 0 || row.Body != nil {
					t.Errorf("the lost row was written: %+v", row.Item)
				}
				free(t, s, tc.stolen)
			})
		}
	}
}

// A claim released by its new holder is lost too.
func TestClaimTakenAndGivenBackIsLost(t *testing.T) {
	s, a := newTable(1, false), &authority{}
	r := runnerOf(s, a, false)
	r.Prepare = func(context.Context, queue.Item) ([]byte, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.rows[0].owner, s.rows[0].Attempts, s.rows[0].Body = "", 1, []byte(`{"theirs":true}`)
		return []byte(`{"ours":true}`), nil
	}
	if _, err := r.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	once(t, a)
	if string(s.rows[0].Body) != `{"theirs":true}` || s.rows[0].Attempts != 1 {
		t.Errorf("%+v", s.rows[0].Item)
	}
}

func TestClaimLostAfterSending(t *testing.T) {
	for name, fail := range map[string]error{"answered": nil, "500": &eta.APIError{Status: 500},
		"429": &eta.APIError{Status: 429}, "400": &eta.APIError{Status: 400}} {
		for _, limit := range []int{1, 100} {
			t.Run(fmt.Sprintf("%s/%d", name, limit), func(t *testing.T) {
				both(t, func(t *testing.T, ordered bool) {
					s, a := newTable(3, true), &authority{}
					r := runnerOf(s, a, ordered)
					r.Limits.Count = limit
					stolen := false
					a.hook = func(items []queue.Item) error {
						if !stolen {
							stolen = true
							s.steal("r000")
						}
						if fail != nil && slices.Contains(ids(items), "r000") {
							return fail
						}
						return nil
					}
					report, err := r.RunOnce(context.Background())
					if err != nil {
						t.Fatal(err)
					}
					if !slices.ContainsFunc(report.Failures, func(e error) bool { return errors.Is(e, queue.ErrClaimLost) }) {
						t.Errorf("not reported: %v", report.Failures)
					}
					if row := s.row("r000"); row.Status != queue.Pending || row.Attempts != 1 || row.owner != "other" {
						t.Errorf("the lost row was written: %+v", row.Item)
					}
					arrived := a.sent()
					switch {
					case ordered && fail == nil && limit == 100: // one request held them all
						once(t, a, "r000", "r001", "r002")
					case ordered && fail == nil:
						once(t, a, "r000")
					case ordered:
						once(t, a)
					case fail == nil:
						once(t, a, "r000", "r001", "r002")
					case name == "400": // the others go, one by one after a refused batch
						once(t, a, "r001", "r002")
					}
					if fail == nil && slices.Contains(arrived, "r001") && s.row("r001").Status == queue.Pending {
						t.Error("the other answers were not saved")
					}
					free(t, s, "r000")
				})
			})
		}
	}
}

// The claim runs out while A is busy, and B takes the row over.
func TestClaimExpiresMidPass(t *testing.T) {
	both(t, func(t *testing.T, ordered bool) {
		for _, during := range []string{"prepare", "request"} {
			s, a := newTable(3, during == "request"), &authority{}
			first, second := runnerOf(s, a, ordered), runnerOf(s, a, ordered)
			var takeover sync.Once
			other := func() {
				takeover.Do(func() {
					s.advance(11 * time.Minute)
					if _, err := second.RunOnce(context.Background()); err != nil {
						t.Error(err)
					}
				})
			}
			second.Prepare = func(context.Context, queue.Item) ([]byte, error) { return []byte(`{"by":2}`), nil }
			first.Prepare = func(context.Context, queue.Item) ([]byte, error) {
				other()
				return []byte(`{"by":1}`), nil
			}
			if during == "request" {
				// ETA has the documents, the answer is still on its way.
				a.hook = func(items []queue.Item) error {
					a.hook = nil
					a.mu.Lock()
					a.arrived = append(a.arrived, ids(items)...)
					a.mu.Unlock()
					other()
					return errors.New("connection reset")
				}
			}
			report, err := first.RunOnce(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			once(t, a, "r000", "r001", "r002")
			free(t, s)
			if during == "prepare" && string(s.row("r000").Body) != `{"by":2}` {
				t.Errorf("body %s", s.row("r000").Body)
			}
			if during == "request" && (len(a.looked) != 3 || len(report.Failures) != 4) {
				t.Errorf("%v %v", a.looked, report.Failures)
			}
		}
	})
}

func TestSplitBatchKeepsItsClaims(t *testing.T) {
	both(t, func(t *testing.T, ordered bool) {
		s, a := newTable(3, true), &authority{}
		r, other := runnerOf(s, a, ordered), runnerOf(s, a, ordered)
		calls := 0
		a.hook = func(items []queue.Item) error {
			calls++
			if calls == 1 {
				return &eta.APIError{Status: 400}
			}
			if calls > 4 {
				return errors.New("the other runner sent")
			}
			// Rows still to be sent stay claimed, and out of the other's reach.
			if want := []string{"r000", "r001", "r002"}[calls-2:]; !slices.Equal(s.owners(), want) {
				t.Errorf("claimed %v, want %v", s.owners(), want)
			}
			s.advance(time.Minute)
			if report, err := other.RunOnce(context.Background()); err != nil || report.Sent != 0 {
				t.Errorf("%+v %v", report, err)
			}
			return nil
		}
		if _, err := r.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		once(t, a, "r000", "r001", "r002")
		free(t, s)
	})
}

func TestUnusedClaimsAreReleased(t *testing.T) {
	broken := errors.New("broken")
	for _, tc := range []struct {
		name      string
		set       func(s *table, a *authority, r *queue.Runner, cancel func())
		err       error
		unordered []string // arrived
		ordered   []string
		kept      []string // claims left to run out; the others are released
	}{
		{"hold", func(_ *table, _ *authority, r *queue.Runner, _ func()) {
			r.Prepare = func(context.Context, queue.Item) ([]byte, error) { return nil, queue.Hold(broken) }
		}, nil, []string{"r000", "r002"}, []string{"r000"}, nil},
		{"stopped at a failed lookup", func(s *table, a *authority, _ *queue.Runner, _ func()) {
			s.rows[1].Attempts, s.rows[1].Body = 1, []byte(`{}`)
			a.lookup = func(queue.Item) (queue.State, error) { return queue.State{}, broken }
		}, nil, []string{"r000", "r002"}, []string{"r000"}, nil},
		{"cancelled in Prepare", func(_ *table, _ *authority, r *queue.Runner, cancel func()) {
			r.Prepare = func(ctx context.Context, _ queue.Item) ([]byte, error) { cancel(); return nil, ctx.Err() }
		}, context.Canceled, nil, nil, nil},
		{"cancelled after Prepare", func(_ *table, _ *authority, r *queue.Runner, cancel func()) {
			r.Prepare = func(context.Context, queue.Item) ([]byte, error) { cancel(); return []byte(`{}`), nil }
		}, context.Canceled, nil, nil, nil},
		{"cancelled in the request", func(_ *table, a *authority, r *queue.Runner, cancel func()) {
			r.Prepare = func(context.Context, queue.Item) ([]byte, error) { return []byte(`{}`), nil }
			r.Limits.Count = 2 // r002 is never handed over
			a.hook = func([]queue.Item) error { cancel(); return context.Canceled }
		}, context.Canceled, nil, nil, []string{"r000", "r001"}},
		{"cancelled while resending one by one", func(_ *table, a *authority, r *queue.Runner, cancel func()) {
			r.Prepare = func(context.Context, queue.Item) ([]byte, error) { return []byte(`{}`), nil }
			calls := 0
			a.hook = func([]queue.Item) error {
				if calls++; calls == 1 {
					return &eta.APIError{Status: 400}
				}
				cancel()
				return context.Canceled
			}
		}, context.Canceled, nil, nil, []string{"r000"}},
		{"store failure before the request", func(s *table, _ *authority, r *queue.Runner, _ func()) {
			r.Prepare = func(context.Context, queue.Item) ([]byte, error) { return []byte(`{}`), nil }
			s.saveErr = func(id string, _ queue.Update) error {
				if id == "r001" {
					return broken
				}
				return nil
			}
		}, broken, nil, nil, nil},
		{"store failure after the request", func(s *table, _ *authority, r *queue.Runner, _ func()) {
			r.Prepare = func(context.Context, queue.Item) ([]byte, error) { return []byte(`{}`), nil }
			s.saveErr = func(id string, u queue.Update) error {
				if id == "r001" && u.Status == queue.Submitted {
					return broken
				}
				return nil
			}
		}, broken, []string{"r000", "r001", "r002"}, []string{"r000", "r001", "r002"}, []string{"r001"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			both(t, func(t *testing.T, ordered bool) {
				s, a := newTable(3, true), &authority{}
				s.rows[1].Body = nil
				r := runnerOf(s, a, ordered)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				tc.set(s, a, r, cancel)
				if _, err := r.RunOnce(ctx); !errors.Is(err, tc.err) {
					t.Fatal(err)
				}
				expect := tc.unordered
				if ordered {
					expect = tc.ordered
				}
				once(t, a, expect...)
				free(t, s, tc.kept...)
			})
		})
	}
}

func TestUnsavedSendWaitsForTheClaimToExpire(t *testing.T) {
	both(t, func(t *testing.T, ordered bool) {
		s, a := newTable(2, true), &authority{}
		first, second := runnerOf(s, a, ordered), runnerOf(s, a, ordered)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// ETA takes the documents, but the pass ends before it hears so.
		a.hook = func(items []queue.Item) error {
			a.hook = nil
			a.arrived = ids(items)
			cancel()
			return context.Canceled
		}
		if _, err := first.RunOnce(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		for _, wait := range []time.Duration{0, 9 * time.Minute} {
			s.advance(wait)
			if report := run(t, second); report.Sent != 0 || len(a.looked) != 0 {
				t.Fatalf("after %v: sent %d, looked up %v", wait, report.Sent, a.looked)
			}
		}
		s.advance(2 * time.Minute)
		report := run(t, second)
		if report.Sent != 0 || !slices.Equal(a.looked, []string{"r000", "r001"}) || s.statuses() != "submitted submitted" {
			t.Errorf("sent %d, looked up %v, %s", report.Sent, a.looked, s.statuses())
		}
		once(t, a, "r000", "r001")
		free(t, s)
	})
}

// Rows another process holds are not touched, not even when a refusal of
// access puts every row off.
func TestOtherClaimsAreLeftAlone(t *testing.T) {
	both(t, func(t *testing.T, ordered bool) {
		s, a := newTable(3, true), &authority{}
		s.rows[0].Attempts = 1
		s.rows[2].Attempts = 2
		s.steal("r002")
		a.lookup = func(queue.Item) (queue.State, error) { return queue.State{}, &eta.APIError{Status: 403} }
		if _, err := runnerOf(s, a, ordered).RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		once(t, a)
		if row := s.row("r002"); row.Attempts != 2 || !row.NextAttempt.IsZero() {
			t.Errorf("%+v", row.Item)
		}
		free(t, s, "r002")

		// Ordered stops at a row it does not get; the rest goes past it.
		s, a = newTable(3, true), &authority{}
		s.steal("r001")
		if _, err := runnerOf(s, a, ordered).RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		if ordered {
			once(t, a, "r000")
		} else {
			once(t, a, "r000", "r002")
		}
		free(t, s, "r001")
	})
}

// staleDue lists rows as they were before another process worked on them.
type staleDue struct {
	*table
	items []queue.Item
}

func (s staleDue) Due(context.Context, int) ([]queue.Item, error) { return s.items, nil }

func TestClaimedRowIsUsedAsItIsNow(t *testing.T) {
	both(t, func(t *testing.T, ordered bool) {
		s, a := newTable(3, true), &authority{}
		items, _ := s.Due(context.Background(), 10)
		s.rows[0].Status = queue.Submitted
		s.rows[1].NextAttempt, s.rows[1].Attempts = now.Add(time.Hour), 1
		r := runnerOf(s, a, ordered)
		r.Store = staleDue{s, items}
		if _, err := r.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		if ordered {
			once(t, a)
		} else {
			once(t, a, "r002")
		}
		free(t, s)
	})
}

func TestNoClaimFieldsWithoutAClaimer(t *testing.T) {
	s, tr, r := setup(t, 2, false)
	r.Store = plain{s, func(u queue.Update) {
		if u.Owner != "" || !u.ClaimUntil.IsZero() {
			t.Errorf("%+v", u)
		}
	}}
	tr.submit = apiErr(400, 0)
	run(t, r)
}

type plain struct {
	*store
	check func(queue.Update)
}

func (s plain) Save(ctx context.Context, id string, u queue.Update) error {
	s.check(u)
	return s.store.Save(ctx, id, u)
}

func TestSubmitTheseRows(t *testing.T) {
	ctx := context.Background()
	s, a := newTable(4, true), &authority{}
	s.rows[0].NextAttempt = now.Add(time.Hour)
	s.rows[1].NextAttempt, s.rows[1].Attempts = now.Add(time.Hour), 1
	a.arrived = []string{"r001"}
	r := runnerOf(s, a, false)
	stale := s.rows[0].Item
	report, err := r.Submit(ctx, stale, queue.Item{ID: "r001"}, stale, queue.Item{ID: "gone"})
	if err != nil || report.Sent != 1 || report.Polled != 0 {
		t.Fatalf("%+v %v", report, err)
	}
	once(t, a, "r000", "r001")
	if got := s.statuses(); got != "submitted submitted pending pending" || !slices.Equal(a.looked, []string{"r001"}) {
		t.Errorf("%s, looked up %v", got, a.looked)
	}
	// The same, now outdated, item sends nothing.
	if report, err := r.Submit(ctx, stale); err != nil || report.Sent != 0 {
		t.Fatalf("%+v %v", report, err)
	}
	once(t, a, "r000", "r001")
	free(t, s)

	r.Ordered = true
	if _, err := r.Submit(ctx, s.rows[2].Item); err == nil {
		t.Error("Submit on an Ordered runner")
	}
	_, tr, without := setup(t, 1, false)
	if _, err := without.Submit(ctx, queue.Item{ID: "a"}); err == nil || len(tr.calls) != 0 {
		t.Errorf("Submit without a Claimer: %v", err)
	}
	once(t, a, "r000", "r001")
}

func TestRefreshTheseRows(t *testing.T) {
	both(t, func(t *testing.T, ordered bool) {
		s, tr, r := setup(t, 4, ordered)
		for _, row := range s.rows[:3] {
			row.Status, row.NextAttempt = queue.Submitted, now.Add(time.Hour)
		}
		r.PollLimit = 1
		report, err := r.Refresh(context.Background(), *s.rows[0], *s.rows[2], *s.rows[3], queue.Item{ID: "b"})
		if err != nil || report.Polled != 2 || report.Sent != 0 || len(tr.calls) != 0 {
			t.Fatalf("%+v %v", report, err)
		}
		if statuses(s) != "valid submitted valid pending" {
			t.Errorf("%s", statuses(s))
		}
	})
}

func TestOnePassAtATime(t *testing.T) {
	s, a := newTable(1, true), &authority{}
	r := runnerOf(s, a, false)
	inside, release := make(chan struct{}), make(chan struct{})
	a.hook = func([]queue.Item) error {
		close(inside)
		<-release
		return nil
	}
	done := make(chan error)
	ctx := context.Background()
	go func() { _, err := r.Submit(ctx, s.rows[0].Item); done <- err }()
	<-inside
	_, run := r.RunOnce(ctx)
	_, submit := r.Submit(ctx)
	_, refresh := r.Refresh(ctx)
	for _, err := range []error{run, submit, refresh} {
		if !errors.Is(err, queue.ErrBusy) {
			t.Errorf("concurrent: %v", err)
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestPhasesAreCopied(t *testing.T) {
	cancel := queue.Request{Phase: queue.PhaseRequested, At: now, FinalAt: now.Add(time.Hour)}
	reject := queue.Request{Phase: queue.PhaseDeclined}
	state := queue.State{Status: queue.Valid, Cancellation: cancel, Rejection: reject}
	s, a := newTable(2, true), &authority{lookup: func(queue.Item) (queue.State, error) { return state, nil }}
	s.rows[0].Attempts = 1
	s.rows[1].Status = queue.Submitted
	r := runnerOf(s, a, false)
	r.Transport = states{a, state}
	run(t, r)
	for _, row := range s.rows {
		if row.Status != queue.Valid || row.cancel != cancel || row.reject != reject {
			t.Errorf("%s: %+v %+v", row.ID, row.cancel, row.reject)
		}
	}
}

type states struct {
	*authority
	state queue.State
}

func (s states) Status(context.Context, queue.Item) (queue.State, error) { return s.state, nil }

func TestRebuildUnsent(t *testing.T) {
	s, tr, r := setup(t, 3, false)
	s.rows[1].Attempts = 1
	built := 0
	prepare := func(_ context.Context, it queue.Item) ([]byte, error) {
		built++
		return fmt.Appendf(nil, `{"%s":%d}`, it.ID, built), nil
	}
	r.RebuildUnsent, r.Prepare = true, prepare
	// Refused outright: nothing was delivered, so both are built again.
	tr.submit = apiErr(429, 0)
	run(t, r)
	s.row("a").NextAttempt, s.row("b").NextAttempt, s.row("c").NextAttempt = time.Time{}, time.Time{}, time.Time{}
	// The answer is lost: from now on the bytes stay.
	tr.submit, tr.bodies = apiErr(500, 0), nil
	run(t, r)
	if want := []string{`{"a":3}`, `{"n":"b"}`, `{"c":4}`}; !slices.Equal(tr.bodies, want) {
		t.Fatalf("sent %q", tr.bodies)
	}
	s.row("a").NextAttempt, s.row("b").NextAttempt, s.row("c").NextAttempt = time.Time{}, time.Time{}, time.Time{}
	tr.submit, tr.bodies = nil, nil
	run(t, r)
	if built != 4 || !slices.Equal(tr.bodies, []string{`{"a":3}`, `{"n":"b"}`, `{"c":4}`}) {
		t.Errorf("%d built, sent %q", built, tr.bodies)
	}

	// Held: the other rows go as stored.
	s, tr, r = setup(t, 3, false)
	r.RebuildUnsent, built = true, 0
	r.Prepare = func(context.Context, queue.Item) ([]byte, error) {
		built++
		return nil, queue.Hold(errors.New("no signer"))
	}
	run(t, r)
	if built != 1 || !slices.Equal(tr.bodies, []string{`{"n":"b"}`, `{"n":"c"}`}) || string(s.row("a").Body) != `{"n":"a"}` {
		t.Errorf("%d built, sent %q", built, tr.bodies)
	}

	for name, set := range map[string]func(*queue.Runner){
		"ordered":         func(r *queue.Runner) { r.Ordered = true },
		"without Prepare": func(r *queue.Runner) { r.Prepare = nil },
	} {
		_, tr, r := setup(t, 1, false)
		r.RebuildUnsent, r.Prepare = true, prepare
		set(r)
		if _, err := r.RunOnce(context.Background()); err == nil || len(tr.calls) != 0 {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// guard fails the test when the store is used during a request.
type guard struct {
	*table
	t      *testing.T
	flying *bool
}

func (g guard) idle() {
	if *g.flying {
		g.t.Error("store called during a request")
	}
}

func (g guard) Claim(ctx context.Context, id, owner string, until time.Time) (queue.Item, bool, error) {
	g.idle()
	return g.table.Claim(ctx, id, owner, until)
}

func (g guard) Release(ctx context.Context, id, owner string) error {
	g.idle()
	return g.table.Release(ctx, id, owner)
}

func (g guard) Save(ctx context.Context, id string, u queue.Update) error {
	g.idle()
	return g.table.Save(ctx, id, u)
}

func TestClaimerIsNotCalledDuringARequest(t *testing.T) {
	s, a, flying := newTable(3, true), &authority{}, new(bool)
	s.rows[0].Attempts = 1
	a.lookup = func(queue.Item) (queue.State, error) {
		*flying = true
		defer func() { *flying = false }()
		return queue.State{}, queue.ErrNotFound
	}
	calls := 0
	a.hook = func([]queue.Item) error {
		*flying = true
		defer func() { *flying = false }()
		if calls++; calls == 1 {
			return &eta.APIError{Status: 400}
		}
		return nil
	}
	r := runnerOf(s, a, false)
	r.Store = guard{s, t, flying}
	run(t, r)
	once(t, a, "r000", "r001", "r002")
}

// picky is an authority that fails a request holding r001 among others,
// refusing that row itself.
type picky struct {
	*authority
	status int
}

func (p picky) Submit(ctx context.Context, items []queue.Item) ([]queue.Result, error) {
	if len(items) > 1 && slices.Contains(ids(items), "r001") {
		if p.hook != nil {
			if err := p.hook(items); err != nil {
				return nil, err
			}
		}
		return []queue.Result{{ID: "r001"}}, &eta.APIError{Status: p.status}
	}
	return p.authority.Submit(ctx, items)
}

func TestClaimsOfRefusedRows(t *testing.T) {
	for _, status := range []int{400, 500} {
		both(t, func(t *testing.T, ordered bool) {
			s, a := newTable(3, true), &authority{}
			r := runnerOf(s, a, ordered)
			r.Transport = picky{a, status}
			if _, err := r.RunOnce(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := s.row("r001"); got.Status != queue.Invalid || got.Attempts != 0 {
				t.Errorf("%+v", got.Item)
			}
			if status == 400 {
				once(t, a, "r000", "r002")
			}
			free(t, s)
		})
	}
}

// The claim on the refused row is lost while the request is out.
func TestClaimLostOnARefusedRow(t *testing.T) {
	both(t, func(t *testing.T, ordered bool) {
		s, a := newTable(3, true), &authority{}
		r := runnerOf(s, a, ordered)
		r.Transport = picky{a, 400}
		a.hook = func(items []queue.Item) error {
			if len(items) > 1 {
				s.steal("r001")
			}
			return nil
		}
		report, err := r.RunOnce(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(report.Failures, func(e error) bool { return errors.Is(e, queue.ErrClaimLost) }) {
			t.Errorf("not reported: %v", report.Failures)
		}
		if row := s.row("r001"); row.Status != queue.Pending || row.owner != "other" {
			t.Errorf("the lost row was written: %+v", row.Item)
		}
		if ordered {
			once(t, a, "r000") // r002 must not overtake r001
		} else {
			once(t, a, "r000", "r002")
		}
		free(t, s, "r001")
	})
}

// A store that fails on the refused row does not stop the others being saved.
func TestSaveFailureOnARefusedRow(t *testing.T) {
	broken := errors.New("broken")
	s, a := newTable(3, true), &authority{}
	s.saveErr = func(_ string, u queue.Update) error {
		if u.Status == queue.Invalid {
			return broken
		}
		return nil
	}
	r := runnerOf(s, a, false)
	r.Transport = picky{a, 500}
	if _, err := r.RunOnce(context.Background()); !errors.Is(err, broken) {
		t.Fatal(err)
	}
	for _, id := range []string{"r000", "r002"} {
		if row := s.row(id); row.NextAttempt.IsZero() || row.Attempts != 1 {
			t.Errorf("%+v", row.Item)
		}
	}
	free(t, s, "r001") // its outcome is not saved, so its claim runs out
}

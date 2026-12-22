package queue_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/queue"
)

func TestHold(t *testing.T) {
	broken := errors.New("the signer cannot sign")
	if queue.Hold(nil) != nil || !errors.Is(queue.Hold(broken), broken) || queue.Hold(broken).Error() != broken.Error() {
		t.Fatal("Hold")
	}
	both(t, func(t *testing.T, ordered bool) {
		s, tr, r := setup(t, 30, ordered)
		for i, row := range s.rows {
			if i != 0 && i != 29 {
				row.Body = nil
			}
		}
		calls := 0
		r.Prepare = func(context.Context, queue.Item) ([]byte, error) {
			calls++
			// Even field errors inside a Hold say nothing about the row.
			return nil, queue.Hold(errors.Join(broken, eta.FieldErrors{{Field: "x", Code: "required"}}))
		}
		report := run(t, r)
		if calls != 1 || len(report.Failures) != 1 || !errors.Is(report.Failures[0], broken) {
			t.Fatalf("%d calls, %v", calls, report.Failures)
		}
		want(t, s, "b", queue.Pending, 0, 15*time.Minute, queue.CodeHeld)
		want(t, s, "c", queue.Pending, 0, 0, "")
		// Rows with a body still go, unless that would overtake the held one.
		sent := slices.Concat(tr.calls...)
		if wanted := map[bool][]string{false: {"a", string(rune('a' + 29))}, true: {"a"}}[ordered]; !slices.Equal(sent, wanted) {
			t.Errorf("sent %q, want %q", sent, wanted)
		}
		// Once per pass, not once per row.
		for range 3 {
			s.row("b").NextAttempt = time.Time{}
			run(t, r)
		}
		if calls != 4 {
			t.Errorf("%d calls in 4 passes", calls)
		}
	})
}

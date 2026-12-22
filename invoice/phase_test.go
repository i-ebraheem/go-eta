package invoice_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/invoice"
	"github.com/i-ebraheem/go-eta/queue"
)

// dates of one request: requested, delayed to and declined. "" is left out.
type dates struct{ requested, delayed, declined string }

func TestCancellationAndRejectionPhases(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	const (
		before = "2026-03-08T12:00:00Z" // a request
		later  = "2026-03-09T12:00:00Z" // a decline, or a second request
		past   = "2026-03-09T23:00:00Z" // a window that has ended
		exact  = "2026-03-10T12:00:00Z"
		future = "2026-03-11T12:00:00Z"
		bad    = "next Tuesday"
	)
	at := func(s string) time.Time {
		v, _ := time.Parse(time.RFC3339, s)
		return v
	}
	const (
		none      = queue.PhaseNone
		requested = queue.PhaseRequested
		declined  = queue.PhaseDeclined
		final     = queue.PhaseFinal
	)
	for _, tc := range []struct {
		name string
		said bool // ETA's status says cancelled or rejected
		d    dates
		want queue.Phase
	}{
		{"nothing", false, dates{}, none},
		{"only a delayed date", false, dates{delayed: past}, none},
		{"status alone", true, dates{}, final},
		{"asked", false, dates{before, future, ""}, requested},
		{"asked, status already says so", true, dates{before, future, ""}, requested},
		{"window over", true, dates{before, past, ""}, final},
		{"window ends now", true, dates{before, exact, ""}, final},
		{"window over, status still valid", false, dates{before, past, ""}, requested},
		{"no delayed date", true, dates{before, "", ""}, final},
		{"no delayed date, status valid", false, dates{before, "", ""}, requested},
		{"delayed date unreadable", true, dates{before, bad, ""}, requested},
		{"delayed date without a request", true, dates{"", future, ""}, requested},
		{"request unreadable, status valid", false, dates{bad, "", ""}, requested},
		{"request unreadable, window over", true, dates{bad, past, ""}, final},
		{"declined", false, dates{before, future, later}, declined},
		{"declined, status still says so", true, dates{before, past, later}, declined},
		{"declined at the same moment", true, dates{before, past, before}, declined},
		{"declined without a request date", true, dates{"", "", later}, declined},
		{"declined, unreadable and no request date", true, dates{"", "", bad}, declined},
		{"decline unreadable", true, dates{before, past, bad}, requested},
		{"decline unreadable, status valid", false, dates{before, "", bad}, requested},
		{"request unreadable beside a decline", true, dates{bad, past, later}, requested},
		{"asked again after a decline", false, dates{later, future, before}, requested},
		{"asked again, status says so", true, dates{later, future, before}, requested},
		{"asked again, window over", true, dates{later, past, before}, final},
		{"asked again, the old window", true, dates{later, "2026-03-08T13:00:00Z", before}, requested},
		{"no zone", true, dates{"2026-03-08T12:00:00.1234567", "2026-03-10T11:59:59", ""}, final},
		{"no zone, not yet", true, dates{"2026-03-08T12:00:00", "2026-03-10T12:00:01", ""}, requested},
		{"offset", true, dates{before, "2026-03-10T14:30:00+02:00", ""}, requested},
		{"minutes only", true, dates{"2026-03-08T12:00Z", "2026-03-10T11:00Z", ""}, final},
	} {
		for _, kind := range []struct {
			name, said, field string
			status            queue.Status
		}{
			{"cancellation", "Cancelled", "cancel", queue.Cancelled},
			{"rejection", "Rejected", "reject", queue.Rejected},
		} {
			t.Run(kind.name+"/"+tc.name, func(t *testing.T) {
				title := strings.ToUpper(kind.field[:1]) + kind.field[1:]
				details := map[string]any{"status": "Valid", "documentStatusReason": "why"}
				if tc.said {
					details["status"] = kind.said
				}
				for field, value := range map[string]string{kind.field + "RequestDate": tc.d.requested,
					kind.field + "RequestDelayedDate": tc.d.delayed, "decline" + title + "RequestDate": tc.d.declined} {
					if value != "" {
						details[field] = value
					}
				}
				body, _ := json.Marshal(details)
				tr := invoice.Transport{Client: frozen(t, now, string(body)), Now: func() time.Time { return now }}
				got, err := tr.Status(context.Background(), queue.Item{UUID: "u"})
				if err != nil {
					t.Fatal(err)
				}
				request, other := got.Cancellation, got.Rejection
				if kind.status == queue.Rejected {
					request, other = other, request
				}
				status := queue.Valid
				if tc.want == final {
					status = kind.status
				}
				if got.Status != status || request.Phase != tc.want || other != (queue.Request{}) {
					t.Errorf("%s %q, want %s %q (other %+v)", got.Status, request.Phase, status, tc.want, other)
				}
				if tc.want != none && (!request.At.IsZero() && tc.d.requested == "" ||
					tc.d.requested == before && !request.At.Equal(at(before)) ||
					tc.d.delayed == future && !request.FinalAt.Equal(at(future))) {
					t.Errorf("times %+v", request)
				}
				if reason := len(got.Errors) == 1; reason != (status == queue.Rejected) {
					t.Errorf("errors %+v", got.Errors)
				}
			})
		}
	}
}

// frozen answers every details call with body, its Date header set to at.
func frozen(t *testing.T, at time.Time, body string) *eta.Client {
	t.Helper()
	return clocked(t, at, func() time.Time { return at }, body)
}

// clocked is a client whose clock is local, talking to a server whose clock is
// server.
func clocked(t *testing.T, server time.Time, local func() time.Time, body string) *eta.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Date", server.UTC().Format(http.TimeFormat))
		if r.URL.Path == "/connect/token" {
			_, _ = io.WriteString(w, `{"access_token":"token","expires_in":3600}`)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	c, err := eta.New(eta.Options{Endpoints: eta.Endpoints{Identity: srv.URL, API: srv.URL}, ClientID: "cid",
		ClientSecret: "secret", MinInterval: -1, SearchInterval: -1, Now: local})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPhasesUseETAsClock(t *testing.T) {
	real := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	details := func(delayed time.Duration) string {
		return `{"status":"Cancelled","cancelRequestDate":"2026-03-08T12:00:00Z","cancelRequestDelayedDate":"` +
			real.Add(delayed).Format(time.RFC3339) + `"}`
	}
	for _, skew := range []time.Duration{-3 * time.Hour, 3 * time.Hour} { // the local clock's error
		local := func() time.Time { return real.Add(skew) }
		for delayed, want := range map[time.Duration]queue.Status{-time.Hour: queue.Cancelled, time.Hour: queue.Valid} {
			tr := invoice.Transport{Client: clocked(t, real, local, details(delayed)), Now: local}
			got, err := tr.Status(context.Background(), queue.Item{UUID: "u"})
			if err != nil || got.Status != want {
				t.Errorf("local clock off by %v, window at %v: %s %v", skew, delayed, got.Status, err)
			}
		}
	}
}

func TestLookupReadsCancellationFromDetails(t *testing.T) {
	body := []byte(`{"internalID":"A","dateTimeIssued":"2026-01-01T10:00:00Z","issuer":{"id":"1"}}`)
	const open = `,"cancelRequestDate":"2026-01-02T00:00:00Z","cancelRequestDelayedDate":"2999-01-01T00:00:00Z"}`
	for _, tc := range []struct {
		search, details string
		want            queue.Status
		cancel, reject  queue.Phase
	}{
		{"Cancelled", `{"status":"Cancelled"` + open, queue.Valid, queue.PhaseRequested, ""},
		{"Cancelled", `{"status":"Cancelled"}`, queue.Cancelled, queue.PhaseFinal, ""},
		{"Cancelled", `{"status":"Valid"}`, queue.Valid, "", ""},
		{"Cancelled", `{"status":"Something new"}`, "", "", ""},
		{"Rejected", `{"status":"Rejected","rejectRequestDate":"2026-01-02T00:00:00Z","declineRejectRequestDate":"2026-01-03T00:00:00Z"}`,
			queue.Valid, "", queue.PhaseDeclined},
		{"Rejected", `{"status":"Rejected"}`, queue.Rejected, "", queue.PhaseFinal},
		{"Rejected", `{"status":"Something new"}`, "", "", ""},
	} {
		search := `{"result":[{"uuid":"U","internalId":"A","issuerId":"1","dateTimeIssued":"2026-01-01T10:00:00Z","status":"` +
			tc.search + `"}],"metadata":{"continuationToken":"EndofResultSet"}}`
		got, err := invoice.Transport{Client: searchFake(t, search, tc.details)}.Lookup(context.Background(), queue.Item{Body: body})
		if err != nil || got.UUID != "U" || got.Status != tc.want || got.Cancellation.Phase != tc.cancel || got.Rejection.Phase != tc.reject {
			t.Errorf("%s, %s: %+v %v", tc.search, tc.details, got, err)
		}
	}
	// Details that cannot be read answer nothing.
	search := `{"result":[{"uuid":"U","internalId":"A","issuerId":"1","dateTimeIssued":"2026-01-01T10:00:00Z","status":"Cancelled"}],` +
		`"metadata":{"continuationToken":"EndofResultSet"}}`
	_, err := invoice.Transport{Client: searchFake(t, search, `{}`)}.Lookup(context.Background(), queue.Item{Body: body})
	if err == nil || errors.Is(err, queue.ErrNotFound) {
		t.Errorf("unreadable details: %v", err)
	}
}

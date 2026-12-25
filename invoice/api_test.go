package invoice_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/etatest"
	"github.com/i-ebraheem/go-eta/invoice"
	"github.com/i-ebraheem/go-eta/queue"
)

func fake(t *testing.T) (*etatest.Server, *eta.Client) {
	t.Helper()
	srv, ep := etatest.New(etatest.Options{TB: t, ClientID: "cid", ClientSecret: "secret"})
	c, err := eta.New(eta.Options{Endpoints: ep, ClientID: "cid", ClientSecret: "secret", MinInterval: -1, SearchInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	return srv, c
}

func TestAPIAgainstFakeServer(t *testing.T) {
	srv, c := fake(t)
	ctx := context.Background()
	// Unsigned (0.9) documents are accepted by the fake without a signature.
	doc := func(iid string) []byte {
		return []byte(`{"documentType":"I","documentTypeVersion":"0.9","internalID":"` + iid + `"}`)
	}
	srv.Reject["BAD-1"] = "Receiver id is invalid"
	res, err := invoice.Submit(ctx, c, [][]byte{doc("OK-1"), doc("BAD-1")})
	if err != nil {
		t.Fatal(err)
	}
	if res.SubmissionUUID == "" || len(res.AcceptedDocuments) != 1 || len(res.RejectedDocuments) != 1 {
		t.Fatalf("submission %+v", res)
	}
	if res.RejectedDocuments[0].InternalID != "BAD-1" || len(res.RejectedDocuments[0].Error.Details) != 1 {
		t.Errorf("rejected %+v", res.RejectedDocuments[0])
	}
	uuid := res.AcceptedDocuments[0].UUID

	det, err := invoice.GetDetails(ctx, c, uuid)
	if err != nil || det.Status != "Valid" || det.LongID == "" {
		t.Fatalf("details %+v %v", det, err)
	}
	srv.Status[uuid] = "Invalid"
	det, _ = invoice.GetDetails(ctx, c, uuid)
	if errs := det.Errors(); len(errs) != 1 || errs[0] != (eta.FieldError{Field: "taxType", Code: "CF310", Message: "Core fields validator: Invalid tax type"}) {
		t.Errorf("errors %+v", errs)
	}

	// Throttling: 429 with Retry-After is a temporary error.
	srv.FailNext = 429
	_, err = invoice.GetDetails(ctx, c, uuid)
	var ae *eta.APIError
	if !errors.As(err, &ae) || !ae.Temporary() || ae.RetryAfter != time.Second {
		t.Fatalf("429: %v", err)
	}

	recent, err := invoice.Recent(ctx, c, 1, 10)
	if err != nil || len(recent) != 1 || recent[0].InternalID != "OK-1" {
		t.Errorf("recent %+v %v", recent, err)
	}
	if err := invoice.Cancel(ctx, c, uuid, ""); err == nil {
		t.Error("cancel without a reason accepted")
	}
	if err := invoice.Cancel(ctx, c, uuid, "wrong price"); err != nil {
		t.Fatal(err)
	}
	if srv.Cancelled[uuid] != "wrong price" || srv.TokenCalls != 1 {
		t.Errorf("cancelled %q, %d token calls", srv.Cancelled[uuid], srv.TokenCalls)
	}

	for name, docs := range map[string][][]byte{
		"empty":    nil,
		"too many": slices.Repeat([][]byte{doc("X")}, invoice.MaxDocumentsPerSubmission+1),
		"too big":  {make([]byte, invoice.MaxSubmissionBytes)},
		"not JSON": {[]byte(`{}],"x":[`)},
	} {
		if _, err := invoice.Submit(ctx, c, docs); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// memStore is a minimal application table.
type memStore struct {
	ids  []string
	rows map[string]*queue.Item
	errs map[string][]eta.FieldError
}

func newMemStore(n int) *memStore {
	m := &memStore{rows: map[string]*queue.Item{}, errs: map[string][]eta.FieldError{}}
	for i := 1; i <= n; i++ {
		id := strconv.Itoa(i)
		m.ids = append(m.ids, id)
		m.rows[id] = &queue.Item{ID: id, Status: queue.Pending}
	}
	return m
}

func (m *memStore) list(limit int, ok func(queue.Status) bool) (out []queue.Item) {
	for _, id := range m.ids {
		if r := m.rows[id]; ok(r.Status) && len(out) < limit {
			out = append(out, *r)
		}
	}
	return out
}

func (m *memStore) Due(_ context.Context, n int) ([]queue.Item, error) {
	return m.list(n, func(s queue.Status) bool { return s == queue.Pending }), nil
}

func (m *memStore) ToPoll(_ context.Context, n int) ([]queue.Item, error) {
	return m.list(n, func(s queue.Status) bool { return s == queue.Submitted }), nil
}

func (m *memStore) Save(_ context.Context, id string, u queue.Update) error {
	r := m.rows[id]
	r.Status, r.Attempts, r.NextAttempt = u.Status, u.Attempts, u.NextAttempt
	m.errs[id] = u.Errors
	if len(u.Body) > 0 {
		r.Body = bytes.Clone(u.Body)
	}
	if u.UUID != "" {
		r.UUID = u.UUID
	}
	return nil
}

func TestQueueWithInvoices(t *testing.T) {
	srv, c := fake(t)
	ctx := context.Background()
	s := testSigner(t)
	store := newMemStore(2)
	clock := time.Now()
	prepared := 0
	runner := &queue.Runner{
		Store: store, Transport: invoice.Transport{Client: c}, StatusInterval: -1,
		Now: func() time.Time { return clock },
		Prepare: func(ctx context.Context, it queue.Item) ([]byte, error) {
			prepared++
			signed, err := invoice.Sign(ctx, s, awkwardDoc(t, "INV-"+it.ID), time.Now())
			return signed.Body, err
		},
	}
	// ETA processes the submission but the answer never arrives.
	srv.LoseResponse = true
	report, err := runner.RunOnce(ctx)
	if err != nil || len(report.Failures) != 1 {
		t.Fatalf("%+v %v", report, err)
	}
	for _, id := range store.ids {
		if r := store.rows[id]; r.Status != queue.Pending || r.Attempts != 1 || len(r.Body) == 0 {
			t.Fatalf("after the lost answer: %+v", r)
		}
	}
	// No answer was read, so only the lock orders these reads after the fake's
	// writes. The deferred unlock lets a failed check end the test cleanly.
	func() {
		srv.Mu.Lock()
		defer srv.Mu.Unlock()
		// Hashed, stored and sent bytes are the same, unescaped.
		if len(srv.Bodies) != 1 || len(srv.SignatureErrors) != 0 {
			t.Fatalf("%d submissions, %v", len(srv.Bodies), srv.SignatureErrors)
		}
		want := slices.Concat([]byte(`{"documents":[`), store.rows["1"].Body, []byte(","), store.rows["2"].Body, []byte(`]}`))
		if !bytes.Equal(srv.Bodies[0], want) || !bytes.Contains(want, []byte("& <fittings>")) {
			t.Fatalf("sent bytes differ from the stored ones:\n%s", srv.Bodies[0])
		}
	}()

	// The next pass finds both and does not send them again.
	clock = clock.Add(time.Hour)
	report, err = runner.RunOnce(ctx)
	if err != nil || len(report.Failures) != 0 {
		t.Fatalf("%+v %v", report, err)
	}
	for _, id := range store.ids {
		if r := store.rows[id]; r.Status != queue.Valid || r.UUID != srv.UUIDFor("INV-"+id) {
			t.Errorf("row %s: %+v", id, r)
		}
	}
	srv.Mu.Lock()
	defer srv.Mu.Unlock()
	if len(srv.Bodies) != 1 || prepared != 2 {
		t.Errorf("%d submissions, %d prepared", len(srv.Bodies), prepared)
	}
}

func TestLookupNotFoundAndRefusals(t *testing.T) {
	srv, c := fake(t)
	ctx := context.Background()
	tr := invoice.Transport{Client: c}
	body := []byte(`{"documentTypeVersion":"0.9","internalID":"A","dateTimeIssued":"2026-01-01T00:00:00Z","issuer":{"id":"1"}}`)
	if _, err := tr.Lookup(ctx, queue.Item{Body: body}); !errors.Is(err, queue.ErrNotFound) {
		t.Fatalf("empty list: %v", err)
	}
	srv.Reject["B"] = "no"
	res, err := tr.Submit(ctx, []queue.Item{
		{ID: "1", Body: body}, {ID: "2", Body: body},
		{ID: "3", Body: []byte(`{"internalID":"B"}`)}, {ID: "4", Body: []byte(`nonsense`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range res {
		if r.Accepted {
			got[r.ID] = "accepted"
		} else {
			got[r.ID] = r.Errors[0].Code
		}
	}
	if got["1"] != "accepted" || got["2"] != invoice.CodeDuplicateInternalID || got["3"] != "CF001" || got["4"] != invoice.CodeBadBody {
		t.Errorf("%v", got)
	}
	st, err := tr.Lookup(ctx, queue.Item{Body: body})
	if err != nil || st.Status != queue.Valid || st.UUID != srv.UUIDFor("A") {
		t.Errorf("lookup %+v %v", st, err)
	}
	// Same internal ID issued at another time is a different document.
	other := bytes.Replace(body, []byte("2026-01-01"), []byte("2026-01-02"), 1)
	if _, err := tr.Lookup(ctx, queue.Item{Body: other}); !errors.Is(err, queue.ErrNotFound) {
		t.Errorf("other issue time: %v", err)
	}
	// A failing list is not "not found".
	srv.FailNext = 500
	if _, err := tr.Lookup(ctx, queue.Item{Body: body}); err == nil || errors.Is(err, queue.ErrNotFound) {
		t.Errorf("failed lookup: %v", err)
	}
	// An invalid or cancelled match is the same document: its state is reported.
	for status, want := range map[string]queue.Status{"Invalid": queue.Invalid, "Cancelled": queue.Cancelled} {
		srv.Status[st.UUID] = status
		got, err := tr.Lookup(ctx, queue.Item{Body: body})
		if err != nil || got.Status != want || (want == queue.Invalid) != (len(got.Errors) == 1) {
			t.Errorf("%s: %+v %v", status, got, err)
		}
	}
	srv.Status[st.UUID] = "Invalid"
	det, err := tr.Status(ctx, queue.Item{UUID: st.UUID})
	if err != nil || det.Status != queue.Invalid || len(det.Errors) != 1 {
		t.Errorf("invalid: %+v %v", det, err)
	}
}

func TestLookupFollowsContinuationToken(t *testing.T) {
	_, c := fake(t)
	ctx := context.Background()
	// 101 documents share the internal ID; only the oldest has the wanted time.
	doc := func(hour int) []byte {
		return []byte(`{"documentTypeVersion":"0.9","internalID":"A","dateTimeIssued":"2026-01-01T` +
			strconv.Itoa(hour) + `:00:00Z","issuer":{"id":"1"}}`)
	}
	docs := [][]byte{doc(10)}
	for range 100 {
		docs = append(docs, doc(11))
	}
	for _, batch := range [][][]byte{docs[:1], docs[1:]} {
		if _, err := invoice.Submit(ctx, c, batch); err != nil {
			t.Fatal(err)
		}
	}
	st, err := invoice.Transport{Client: c}.Lookup(ctx, queue.Item{Body: doc(10)})
	if err != nil || st.UUID != "FAKEUUID000000000000000001" {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestDeclineRawPDFAndSearchPacing(t *testing.T) {
	srv, ep := etatest.New(etatest.Options{TB: t, ClientID: "cid", ClientSecret: "secret"})
	c, err := eta.New(eta.Options{Endpoints: ep, ClientID: "cid", ClientSecret: "secret", MinInterval: -1,
		SearchInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := errors.Join(invoice.DeclineCancellation(ctx, c, "a"), invoice.DeclineRejection(ctx, c, "b")); err != nil {
		t.Fatal(err)
	}
	if srv.Declined["a"] != "cancelation" || srv.Declined["b"] != "rejection" {
		t.Errorf("%v", srv.Declined)
	}
	if raw, err := invoice.Raw(ctx, c, "a"); err != nil || !bytes.Contains(raw, []byte(`"uuid":"a"`)) {
		t.Errorf("raw %s %v", raw, err)
	}
	if pdf, err := invoice.PDF(ctx, c, "a"); err != nil || !bytes.HasPrefix(pdf, []byte("%PDF")) {
		t.Errorf("pdf %q %v", pdf, err)
	}
	q := invoice.SearchQuery{IssueFrom: time.Now().Add(-time.Hour), IssueTo: time.Now()}
	if _, err := invoice.Search(ctx, c, q); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if _, err := invoice.GetDetails(short, c, "a"); err != nil {
		t.Errorf("a status call waited for the search slot: %v", err)
	}
	if _, err := invoice.Search(short, c, q); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("second search: %v", err)
	}
}

// searchFake answers every search with one canned body.
func searchFake(t *testing.T, search, details string) *eta.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/connect/token":
			_, _ = io.WriteString(w, `{"access_token":"token","expires_in":3600}`)
		case r.URL.Path == "/api/v1.0/documents/search":
			_, _ = io.WriteString(w, search)
		default:
			_, _ = io.WriteString(w, details)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := eta.New(eta.Options{Endpoints: eta.Endpoints{Identity: srv.URL, API: srv.URL}, ClientID: "cid",
		ClientSecret: "secret", MinInterval: -1, SearchInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLookupAnswers(t *testing.T) {
	body := []byte(`{"internalID":"A","dateTimeIssued":"2026-01-01T10:00:00Z","issuer":{"id":"1"}}`)
	row := func(status string) string {
		return `{"uuid":"U` + status + `","internalId":"A","issuerId":"1","dateTimeIssued":"2026-01-01T10:00:00Z","status":"` + status + `"}`
	}
	page := func(rows ...string) string {
		return `{"result":[` + strings.Join(rows, ",") + `],"metadata":{"continuationToken":"EndofResultSet"}}`
	}
	const invalid = `{"status":"Invalid","validationResults":{"validationSteps":[{"name":"step","status":"Invalid",` +
		`"error":{"code":"CF1","message":"bad","target":"x"}}]}}`
	lookup := func(search string) (queue.State, error) {
		return invoice.Transport{Client: searchFake(t, search, invalid)}.Lookup(context.Background(), queue.Item{Body: body})
	}

	for search, want := range map[string]queue.State{
		page(row("Cancelled")):                 {Status: queue.Cancelled, UUID: "UCancelled"},
		page(row("Invalid"), row("Valid")):     {Status: queue.Valid, UUID: "UValid"},
		page(row("Cancelled"), row("Invalid")): {Status: queue.Cancelled, UUID: "UCancelled"},
	} {
		st, err := lookup(search)
		if err != nil || st.Status != want.Status || st.UUID != want.UUID {
			t.Errorf("%s: %+v %v", search, st, err)
		}
	}
	st, err := lookup(page(row("Invalid")))
	if err != nil || st.Status != queue.Invalid || len(st.Errors) != 1 || st.Errors[0].Code != "CF1" || st.Errors[0].Field != "x" {
		t.Errorf("invalid: %+v %v", st, err)
	}
	if _, err := lookup(page()); !errors.Is(err, queue.ErrNotFound) {
		t.Errorf("empty result: %v", err)
	}
	for name, search := range map[string]string{
		"missing issuerId":   page(strings.Replace(row("Valid"), `"issuerId":"1",`, "", 1)),
		"missing issue time": page(strings.Replace(row("Valid"), `"dateTimeIssued":"2026-01-01T10:00:00Z",`, "", 1)),
		"missing internalId": page(strings.Replace(row("Valid"), `"internalId":"A",`, "", 1)),
		"missing uuid":       page(strings.Replace(row("Valid"), `"uuid":"UValid",`, "", 1)),
		"missing result":     `{"metadata":{"continuationToken":"EndofResultSet"}}`,
		"null result":        `{"result":null,"metadata":{"continuationToken":"EndofResultSet"}}`,
		"empty answer":       ``,
		"empty object":       `{}`,
		"missing token":      `{"result":[]}`,
	} {
		if _, err := lookup(search); err == nil || errors.Is(err, queue.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestEmptyAnswersAreErrors(t *testing.T) {
	ctx := context.Background()
	c := searchFake(t, `{}`, `{}`)
	_, recent := invoice.Recent(ctx, c, 1, 10)
	_, details := invoice.GetDetails(ctx, c, "u")
	_, submission := invoice.GetSubmission(ctx, c, "s", 1, 10)
	for name, err := range map[string]error{"recent": recent, "details": details, "submission": submission} {
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// pagedSearch answers one search page per given body, the continuation token
// naming the next.
func pagedSearch(t *testing.T, pages ...string) *eta.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect/token" {
			_, _ = io.WriteString(w, `{"access_token":"token","expires_in":3600}`)
			return
		}
		n, _ := strconv.Atoi(r.URL.Query().Get("continuationToken"))
		next := strconv.Itoa(n + 1)
		if n == len(pages)-1 {
			next = invoice.SearchEnd
		}
		_, _ = io.WriteString(w, `{"result":[`+pages[n]+`],"metadata":{"continuationToken":"`+next+`"}}`)
	}))
	t.Cleanup(srv.Close)
	c, err := eta.New(eta.Options{Endpoints: eta.Endpoints{Identity: srv.URL, API: srv.URL}, ClientID: "cid",
		ClientSecret: "secret", MinInterval: -1, SearchInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A match of unknown status does not hide a valid or submitted one further on.
func TestLookupReadsPastAnUnknownStatus(t *testing.T) {
	body := []byte(`{"internalID":"A","dateTimeIssued":"2026-01-01T10:00:00Z","issuer":{"id":"1"}}`)
	row := func(uuid, status string) string {
		return `{"uuid":"` + uuid + `","internalId":"A","issuerId":"1","dateTimeIssued":"2026-01-01T10:00:00Z","status":"` +
			status + `"}`
	}
	lookup := func(pages ...string) (queue.State, error) {
		return invoice.Transport{Client: pagedSearch(t, pages...)}.Lookup(context.Background(), queue.Item{Body: body})
	}
	for _, tc := range []struct {
		pages []string
		uuid  string
	}{
		{[]string{row("new", "Novel"), row("live", "Valid")}, "live"},
		{[]string{row("new", "Novel"), "", row("live", "Submitted")}, "live"},
		{[]string{row("new", "Novel"), row("gone", "Cancelled")}, "new"},
		{[]string{row("new", "Novel"), ""}, "new"},
	} {
		if st, err := lookup(tc.pages...); err != nil || st.UUID != tc.uuid {
			t.Errorf("%v: %+v %v", tc.pages, st, err)
		}
	}
	// What cannot be read further on still leaves the search inconclusive.
	bad := strings.Replace(row("x", "Valid"), `"issuerId":"1",`, "", 1)
	if st, err := lookup(row("new", "Novel"), bad); err == nil || errors.Is(err, queue.ErrNotFound) {
		t.Errorf("%+v %v", st, err)
	}
}

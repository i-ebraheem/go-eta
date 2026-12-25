package invoice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/queue"
)

// Codes of the row errors the Transport reports itself.
const (
	CodeBadBody             = "bad_body"
	CodeDuplicateInternalID = "duplicate_internal_id"
)

// Transport adapts the invoice API to queue.Runner.
type Transport struct {
	Client *eta.Client
	// Now is the local clock that cancellation and rejection windows are judged
	// by, corrected by Client.ClockSkew once known. Default time.Now.
	Now func() time.Time
}

var (
	_ queue.Transport = Transport{}
	_ queue.Lookuper  = Transport{}
	_ queue.Limiter   = Transport{}
)

// Limits implements queue.Limiter.
func (Transport) Limits() queue.Limits {
	return queue.Limits{Count: MaxDocumentsPerSubmission, Bytes: MaxSubmissionBytes,
		Envelope: len(envelopeStart) + len(envelopeEnd)}
}

type header struct {
	InternalID     string `json:"internalID"`
	DateTimeIssued string `json:"dateTimeIssued"`
	Issuer         struct {
		ID string `json:"id"`
	} `json:"issuer"`
}

// Submit implements queue.Transport. ETA answers by internal ID, so a row
// repeating an internal ID of the batch is left out of the request and refused,
// as is a row whose body cannot be read. Those refusals are returned even when
// the request fails, so the runner does not take such a row for sent. Keep
// internal IDs unique: a repeat in another batch is not caught here, and a
// Lookup can match it to the other row's document when both have the same
// issuer and issue time.
func (t Transport) Submit(ctx context.Context, items []queue.Item) ([]queue.Result, error) {
	var results []queue.Result
	var docs [][]byte
	ids := map[string]string{} // internal ID -> item ID
	refuse := func(id, code, msg string) {
		results = append(results, queue.Result{ID: id, Errors: []eta.FieldError{{Field: "internalID", Code: code, Message: msg}}})
	}
	for _, it := range items {
		var h header
		if json.Unmarshal(it.Body, &h) != nil || h.InternalID == "" {
			refuse(it.ID, CodeBadBody, "the stored body is not a document with an internalID")
			continue
		}
		if _, dup := ids[h.InternalID]; dup {
			refuse(it.ID, CodeDuplicateInternalID, "another document in the batch has the same internalID")
			continue
		}
		ids[h.InternalID] = it.ID
		docs = append(docs, it.Body)
	}
	if len(docs) == 0 {
		return results, nil
	}
	res, err := Submit(ctx, t.Client, docs)
	if err != nil {
		return results, err // only the refusals above
	}
	for _, a := range res.AcceptedDocuments {
		if id, ok := ids[a.InternalID]; ok {
			results = append(results, queue.Result{ID: id, Accepted: true, UUID: a.UUID, LongID: a.LongID,
				SubmissionUUID: res.SubmissionUUID})
		}
	}
	for _, r := range res.RejectedDocuments {
		if id, ok := ids[r.InternalID]; ok {
			results = append(results, queue.Result{ID: id, SubmissionUUID: res.SubmissionUUID, Errors: fieldErrors(r.Error)})
		}
	}
	return results, nil
}

// fieldErrors flattens ETA's nested error to its leaves.
func fieldErrors(e eta.ErrorDetail) []eta.FieldError {
	if len(e.Details) == 0 {
		return []eta.FieldError{{Field: e.Target, Code: e.Code, Message: e.Message}}
	}
	var out []eta.FieldError
	for _, d := range e.Details {
		out = append(out, fieldErrors(d)...)
	}
	return out
}

func status(s string) queue.Status {
	switch strings.ToLower(s) {
	case "submitted":
		return queue.Submitted
	case "valid":
		return queue.Valid
	case "invalid":
		return queue.Invalid
	case "rejected":
		return queue.Rejected
	case "cancelled", "canceled":
		return queue.Cancelled
	}
	return ""
}

// etaNow is the time by ETA's clock, as far as it is known.
func (t Transport) etaNow() time.Time {
	now := time.Now
	if t.Now != nil {
		now = t.Now
	}
	skew, _ := t.Client.ClockSkew() // zero until known
	return now().Add(skew)
}

// readDate reads one of ETA's dates. Without a zone it is taken as UTC.
func readDate(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02T15:04Z07:00"} {
		if at, err := time.Parse(layout, s); err == nil {
			return at, true
		}
	}
	return time.Time{}, false
}

// request reads a cancellation or rejection from its three dates. The SDK
// contradicts itself on what the status is while the other party may still
// decline, so the status (said: ETA says cancelled, or rejected) makes it final
// only when the dates allow that. Anything unreadable keeps it open.
func request(said bool, requestedOn, delayedTo, declinedOn *string, now time.Time) queue.Request {
	text := func(s *string) string {
		if s == nil {
			return ""
		}
		return strings.TrimSpace(*s)
	}
	asked, delayed, declined := text(requestedOn), text(delayedTo), text(declinedOn)
	at, atOK := readDate(asked)
	until, untilOK := readDate(delayed)
	no, noOK := readDate(declined)
	out := queue.Request{At: at, FinalAt: until}
	// A decline older than the latest request no longer counts.
	stands := declined != "" && (asked == "" || atOK && noOK && !no.Before(at))
	unsure := declined != "" && !stands && !(atOK && noOK)
	// A window that ends before its request is another request's.
	over := delayed == "" || untilOK && !until.After(now) && !(atOK && until.Before(at))
	switch {
	case stands:
		out.Phase = queue.PhaseDeclined
	case said && !unsure && over:
		out.Phase = queue.PhaseFinal
	case said || asked != "":
		out.Phase = queue.PhaseRequested
	default:
		return queue.Request{}
	}
	return out
}

// Status implements queue.Transport. A document is Cancelled or Rejected only
// once that is final; while it can still be declined, or after it was, it is
// Valid and State.Cancellation and State.Rejection say where the request is.
func (t Transport) Status(ctx context.Context, item queue.Item) (queue.State, error) {
	if item.UUID == "" {
		return queue.State{}, errors.New("the row has no ETA UUID")
	}
	det, err := GetDetails(ctx, t.Client, item.UUID)
	if err != nil {
		return queue.State{}, err
	}
	out := queue.State{Status: status(det.Status), LongID: det.LongID, SubmissionUUID: det.SubmissionUUID}
	now := t.etaNow()
	out.Cancellation = request(out.Status == queue.Cancelled, det.CancelRequestDate, det.CancelRequestDelayedDate,
		det.DeclineCancelRequestDate, now)
	out.Rejection = request(out.Status == queue.Rejected, det.RejectRequestDate, det.RejectRequestDelayedDate,
		det.DeclineRejectRequestDate, now)
	switch out.Status {
	case queue.Valid, queue.Cancelled, queue.Rejected:
		out.Status = queue.Valid
		if out.Cancellation.Phase == queue.PhaseFinal {
			out.Status = queue.Cancelled
		}
		if out.Rejection.Phase == queue.PhaseFinal {
			out.Status = queue.Rejected
		}
	}
	if out.Status == queue.Invalid {
		out.Errors = det.Errors()
	}
	if (out.Status == queue.Invalid || out.Status == queue.Rejected) && det.DocumentStatusReason != "" {
		out.Errors = append(out.Errors, eta.FieldError{Code: "status_reason", Message: det.DocumentStatusReason})
	}
	return out, nil
}

// lookupWindow is how far around the issue time Lookup searches, and
// lookupPages how many pages of one internal ID it reads before giving up.
const (
	lookupWindow = 24 * time.Hour
	lookupPages  = 20
)

// Lookup implements queue.Lookuper by searching for the body's internalID
// around its issue time, since ETA assigns the UUID of an e-invoice and a lost
// answer leaves none to ask about. ETA does not document exact matching, so
// the internal ID, issuer and issue time are all compared. A match is that
// document whatever its status, including invalid and cancelled; of several,
// a valid or submitted one wins, so pages are read until one is found or the
// search ends. A search result carries no cancellation or
// rejection dates, so those of a cancelled, rejected or invalid match are read
// from its details before answering. ErrNotFound comes only from a complete,
// well-formed answer: anything else is an error, which defers the row. Not
// confirmed against the real ETA: the answer's fields and the indexing delay.
func (t Transport) Lookup(ctx context.Context, item queue.Item) (queue.State, error) {
	if len(item.Body) == 0 {
		return queue.State{}, errors.New("lookup: the row has no stored body")
	}
	var h header
	issued, err := time.Time{}, json.Unmarshal(item.Body, &h)
	if err == nil {
		issued, err = time.Parse(time.RFC3339, h.DateTimeIssued)
	}
	if err != nil || h.InternalID == "" {
		// Such a body can never have been accepted.
		return queue.State{}, queue.ErrNotFound
	}
	q := SearchQuery{InternalID: h.InternalID, IssueFrom: issued.Add(-lookupWindow), IssueTo: issued.Add(lookupWindow), PageSize: 100}
	var best queue.State // the preferred match; no UUID means none yet
	for range lookupPages {
		page, err := Search(ctx, t.Client, q)
		if err != nil {
			return queue.State{}, err
		}
		for _, d := range page.Result {
			if d.InternalID != "" && d.InternalID != h.InternalID {
				continue
			}
			if d.InternalID == "" || d.IssuerID == "" || d.DateTimeIssued == "" {
				return queue.State{}, errors.New("lookup inconclusive: a search result lacks its internal ID, issuer or issue time")
			}
			at, err := time.Parse(time.RFC3339, d.DateTimeIssued)
			if err != nil {
				return queue.State{}, fmt.Errorf("lookup inconclusive: unreadable issue time %q", d.DateTimeIssued)
			}
			if d.IssuerID != h.Issuer.ID || !at.Equal(issued) {
				continue
			}
			if d.UUID == "" {
				return queue.State{}, errors.New("lookup inconclusive: the matching search result has no UUID")
			}
			st := queue.State{Status: status(d.Status), UUID: d.UUID, LongID: d.LongID, SubmissionUUID: d.SubmissionUUID}
			if best.UUID == "" || rank(st.Status) > rank(best.Status) {
				best = st
			}
		}
		if best.UUID != "" && rank(best.Status) >= rank(queue.Submitted) {
			return best, nil
		}
		switch next := page.Metadata.ContinuationToken; next {
		case SearchEnd:
			if best.UUID == "" {
				return queue.State{}, queue.ErrNotFound
			}
			return t.withReasons(ctx, best)
		case "", q.ContinuationToken:
			return queue.State{}, errors.New("lookup inconclusive: the search answer does not say how to go on")
		default:
			q.ContinuationToken = next
		}
	}
	return queue.State{}, errors.New("lookup inconclusive: the search did not end")
}

// rank orders matches of one document, the live ones highest.
func rank(s queue.Status) int {
	switch s {
	case queue.Valid:
		return 5
	case queue.Submitted:
		return 4
	case "": // unknown: assume it is live
		return 3
	case queue.Cancelled:
		return 2
	case queue.Rejected:
		return 1
	}
	return 0 // invalid
}

// withReasons reads the details of a document that no longer stands: why it was
// refused, and whether a cancellation or rejection is final, which a search
// result does not say.
func (t Transport) withReasons(ctx context.Context, found queue.State) (queue.State, error) {
	if found.Status != queue.Invalid && found.Status != queue.Rejected && found.Status != queue.Cancelled {
		return found, nil
	}
	now, err := t.Status(ctx, queue.Item{UUID: found.UUID})
	if err != nil {
		return queue.State{}, err
	}
	// An invalid document never stood, so nothing is left to decline.
	if found.Status == queue.Cancelled && now.Status == queue.Invalid {
		return found, nil
	}
	found.Errors, found.Cancellation, found.Rejection = now.Errors, now.Cancellation, now.Rejection
	// An unknown status must not leave the search's Cancelled or Rejected.
	if now.Status != "" || found.Status != queue.Invalid {
		found.Status = now.Status
	}
	return found, nil
}

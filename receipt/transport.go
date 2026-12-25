package receipt

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/queue"
)

// Codes of the row errors the Transport reports itself.
const (
	CodeBadBody       = "bad_body"
	CodeDuplicateUUID = "duplicate_uuid"
	// CodeReasonsUnavailable: ETA marks the receipt invalid without saying why.
	CodeReasonsUnavailable = "reasons_unavailable"
)

// Transport adapts the receipt API to queue.Runner, which should be Ordered so
// that no receipt overtakes the one it names as previous.
type Transport struct {
	Client *eta.Client
	Quirks Quirks
}

var (
	_ queue.Transport = Transport{}
	_ queue.Lookuper  = Transport{}
	_ queue.Limiter   = Transport{}
)

// Limits implements queue.Limiter.
func (t Transport) Limits() queue.Limits {
	return queue.Limits{Count: MaxReceiptsPerSubmission, Bytes: MaxSubmissionBytes,
		Envelope: len(envelopeStart) + len(envelopeEnd)}
}

func header(body []byte) (uuid, number string, ok bool) {
	var d struct {
		Header struct {
			UUID          string `json:"uuid"`
			ReceiptNumber string `json:"receiptNumber"`
		} `json:"header"`
	}
	err := json.Unmarshal(body, &d)
	return d.Header.UUID, d.Header.ReceiptNumber, err == nil && d.Header.UUID != ""
}

// Submit implements queue.Transport. A row whose body cannot be read, or that
// repeats a uuid of the batch, is left out of the request and refused. Those
// refusals are returned even when the request fails.
func (t Transport) Submit(ctx context.Context, items []queue.Item) ([]queue.Result, error) {
	var results []queue.Result
	var bodies [][]byte
	byUUID := map[string]string{}     // uuid -> item ID
	byNumber := map[string][]string{} // receipt number -> item IDs
	for _, it := range items {
		uuid, number, ok := header(it.Body)
		code, msg := "", ""
		switch {
		case !ok:
			code, msg = CodeBadBody, "the stored body is not a receipt with a uuid"
		case byUUID[uuid] != "":
			code, msg = CodeDuplicateUUID, "another receipt in the batch has the same uuid"
		}
		if code != "" {
			results = append(results, queue.Result{ID: it.ID, Errors: []eta.FieldError{{Field: "header.uuid", Code: code, Message: msg}}})
			continue
		}
		byUUID[uuid] = it.ID
		byNumber[number] = append(byNumber[number], it.ID)
		bodies = append(bodies, it.Body)
	}
	if len(bodies) == 0 {
		return results, nil
	}
	res, err := Submit(ctx, t.Client, bodies, t.Quirks)
	if err != nil {
		return results, err // only the refusals above
	}
	for _, a := range res.AcceptedDocuments {
		if id := byUUID[a.UUID]; id != "" {
			results = append(results, queue.Result{ID: id, Accepted: true, UUID: a.UUID, LongID: a.LongID,
				SubmissionUUID: res.SubmissionUUID})
		}
	}
	for _, r := range res.RejectedDocuments {
		id := byUUID[r.UUID]
		if ids := byNumber[r.ReceiptNumber]; id == "" && len(ids) == 1 {
			id = ids[0]
		}
		if id != "" {
			results = append(results, queue.Result{ID: id, SubmissionUUID: res.SubmissionUUID, Errors: refusal(r.Error)})
		}
	}
	return results, nil
}

// refusal flattens a submission error to its leaves.
func refusal(e Error) []eta.FieldError {
	if len(e.Details) == 0 {
		field := e.PropertyPath
		if field == "" {
			field = e.Target
		}
		return []eta.FieldError{{Field: field, Code: e.Code, Message: e.Message}}
	}
	var out []eta.FieldError
	for _, d := range e.Details {
		out = append(out, refusal(d)...)
	}
	return out
}

// validation flattens a validation finding, keeping both languages.
func validation(e ValidationError) []eta.FieldError {
	var out []eta.FieldError
	if len(e.Inner) == 0 || e.Message != "" || e.MessageAr != "" {
		out = append(out, eta.FieldError{Field: e.PropertyPath, Code: string(e.ErrorCode), Message: e.Message, MessageAr: e.MessageAr})
	}
	for _, in := range e.Inner {
		if in.PropertyPath == "" {
			in.PropertyPath = e.PropertyPath
		}
		out = append(out, validation(in)...)
	}
	return out
}

// errorPages covers the largest submission in pages of 100.
const errorPages = MaxReceiptsPerSubmission / 100

// errorsOf finds a receipt's validation errors in its submission.
func (t Transport) errorsOf(ctx context.Context, submissionUUID, uuid string) ([]eta.FieldError, error) {
	missing := []eta.FieldError{{Code: CodeReasonsUnavailable, Message: "ETA lists no reasons for this receipt"}}
	if submissionUUID == "" {
		return missing, nil
	}
	for page := 1; page <= errorPages; page++ {
		s, err := GetSubmission(ctx, t.Client, submissionUUID, page, 100)
		if err != nil {
			return nil, err
		}
		for _, r := range s.Receipts {
			if !strings.EqualFold(r.UUID, uuid) {
				continue
			}
			var out []eta.FieldError
			for _, e := range r.Errors {
				out = append(out, validation(e.Error)...)
			}
			if out == nil {
				out = missing
			}
			return out, nil
		}
		if len(s.Receipts) == 0 || page >= s.Metadata.TotalPages {
			break
		}
	}
	return missing, nil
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

func (t Transport) state(ctx context.Context, uuid, submissionUUID string, d *DocumentDetails) (queue.State, error) {
	out := queue.State{Status: status(d.Status), LongID: d.LongID, SubmissionUUID: d.SubmissionUUID}
	if out.SubmissionUUID == "" {
		out.SubmissionUUID = submissionUUID
	}
	if out.Status == queue.Invalid {
		// Only the submission lists why. Without it the row waits.
		errs, err := t.errorsOf(ctx, out.SubmissionUUID, uuid)
		if err != nil {
			return queue.State{}, err
		}
		out.Errors = errs
	}
	return out, nil
}

// Status implements queue.Transport.
func (t Transport) Status(ctx context.Context, item queue.Item) (queue.State, error) {
	if item.UUID == "" {
		return queue.State{}, errors.New("the row has no receipt uuid")
	}
	d, err := GetDetails(ctx, t.Client, item.UUID)
	if err != nil {
		return queue.State{}, err
	}
	return t.state(ctx, item.UUID, item.SubmissionUUID, d)
}

// Lookup implements queue.Lookuper: a receipt's uuid is known before it is
// sent. Only ETA's 404 means it was not received.
func (t Transport) Lookup(ctx context.Context, item queue.Item) (queue.State, error) {
	if len(item.Body) == 0 {
		return queue.State{}, errors.New("lookup: the row has no stored body")
	}
	uuid, _, ok := header(item.Body)
	if !ok {
		return queue.State{}, queue.ErrNotFound // such a body can never have been accepted
	}
	d, err := GetDetails(ctx, t.Client, uuid)
	var ae *eta.APIError
	switch {
	case errors.As(err, &ae) && ae.Kind() == eta.KindNotFound:
		return queue.State{}, queue.ErrNotFound
	case err != nil:
		return queue.State{}, err
	}
	out, err := t.state(ctx, uuid, item.SubmissionUUID, d)
	out.UUID = uuid
	return out, err
}

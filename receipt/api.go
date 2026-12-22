package receipt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/i-ebraheem/go-eta"
)

// These calls follow the SDK's descriptions; the response shapes have not been
// confirmed against the real ETA.

const (
	envelopeStart = `{"receipts":[`
	envelopeEnd   = `],"signatures":[]}`
	envelopeBare  = `]}`
)

// Error is ETA's reason for refusing a receipt at submission.
type Error struct {
	Code         string  `json:"code"`
	Message      string  `json:"message"`
	Target       string  `json:"target"`
	PropertyPath string  `json:"propertyPath"`
	Details      []Error `json:"details"`
}

// Accepted is a receipt ETA took for processing.
type Accepted struct {
	UUID          string `json:"uuid"`
	LongID        string `json:"longId"`
	ReceiptNumber string `json:"receiptNumber"`
}

// Refused is a receipt ETA did not take.
type Refused struct {
	UUID          string `json:"uuid"`
	ReceiptNumber string `json:"receiptNumber"`
	Error         Error  `json:"error"`
}

// SubmissionResult is the answer to a submission.
type SubmissionResult struct {
	SubmissionUUID    string     `json:"submissionUUID"`
	AcceptedDocuments []Accepted `json:"acceptedDocuments"`
	RejectedDocuments []Refused  `json:"rejectedDocuments"`
}

// Batch is the submission JSON of the receipts: what Submit sends, and what can
// be uploaded in ETA's portal by hand. Each element is the stored JSON of one
// receipt and is used byte for byte. The SDK's limits are enforced.
func Batch(bodies [][]byte, q Quirks) ([]byte, error) {
	if len(bodies) == 0 {
		return nil, errors.New("nothing to submit")
	}
	if len(bodies) > MaxReceiptsPerSubmission {
		return nil, fmt.Errorf("at most %d receipts per submission", MaxReceiptsPerSubmission)
	}
	end := envelopeEnd
	if q.OmitSignatures {
		end = envelopeBare
	}
	var req bytes.Buffer
	req.WriteString(envelopeStart)
	for i, b := range bodies {
		if !json.Valid(b) {
			return nil, fmt.Errorf("receipt %d is not valid JSON", i)
		}
		if i > 0 {
			req.WriteByte(',')
		}
		req.Write(b)
	}
	req.WriteString(end)
	if req.Len() > MaxSubmissionBytes {
		return nil, fmt.Errorf("submission is %d bytes; the limit is %d", req.Len(), MaxSubmissionBytes)
	}
	return req.Bytes(), nil
}

// Submit sends receipts, as the Batch of their stored bodies.
func Submit(ctx context.Context, c *eta.Client, bodies [][]byte, q Quirks) (*SubmissionResult, error) {
	req, err := Batch(bodies, q)
	if err != nil {
		return nil, err
	}
	var out SubmissionResult
	if err := c.Do(ctx, http.MethodPost, "/api/v1/receiptsubmissions", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DocumentDetails is the state of one receipt.
type DocumentDetails struct {
	UUID           string
	LongID         string
	ReceiptNumber  string
	SubmissionUUID string
	Status         string // Submitted, Valid, Invalid, Cancelled, ... as ETA writes it
}

// GetDetails fetches a receipt's state. Validation errors are not part of it:
// see GetSubmission.
func GetDetails(ctx context.Context, c *eta.Client, uuid string) (*DocumentDetails, error) {
	type summary struct {
		UUID          string `json:"uuid"`
		LongID        string `json:"longId"`
		ReceiptNumber string `json:"receiptNumber"`
		Status        string `json:"status"`
	}
	var raw struct {
		summary
		SubmissionUUID string  `json:"submissionUUID"`
		Receipt        summary `json:"receipt"`
	}
	if err := c.Do(ctx, http.MethodGet, "/api/v1/receipts/"+url.PathEscape(uuid)+"/details", nil, &raw); err != nil {
		return nil, err
	}
	// The status is documented under "receipt"; the top level is tolerated.
	pick := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	out := &DocumentDetails{
		UUID: pick(raw.Receipt.UUID, raw.UUID), LongID: pick(raw.Receipt.LongID, raw.LongID),
		ReceiptNumber: pick(raw.Receipt.ReceiptNumber, raw.ReceiptNumber),
		Status:        pick(raw.Receipt.Status, raw.Status), SubmissionUUID: raw.SubmissionUUID,
	}
	if out.Status == "" {
		return nil, errors.New("ETA's answer holds no receipt status")
	}
	return out, nil
}

// Raw fetches a receipt as submitted, with ETA's additions.
func Raw(ctx context.Context, c *eta.Client, uuid string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.Do(ctx, http.MethodGet, "/api/v1/receipts/"+url.PathEscape(uuid)+"/raw", nil, &out)
	if err == nil && len(out) == 0 {
		err = errors.New("ETA's answer holds no receipt")
	}
	return out, err
}

// Text is a value ETA may write as a string or a number.
type Text string

// UnmarshalJSON implements json.Unmarshaler.
func (t *Text) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		s = string(b)
	}
	*t = Text(s)
	return nil
}

// ValidationError is one finding of a validation step, in both languages.
type ValidationError struct {
	PropertyPath string            `json:"propertyPath"`
	ErrorCode    Text              `json:"errorCode"`
	Message      string            `json:"error"`
	MessageAr    string            `json:"errorAr"`
	Inner        []ValidationError `json:"innerError"`
}

// StepError is a failed validation step.
type StepError struct {
	StepName   string          `json:"stepName"`
	StepNameAr string          `json:"stepNameAr"`
	Error      ValidationError `json:"error"`
}

// Summary is a receipt as listed by GetSubmission, Search and Recent.
type Summary struct {
	UUID           string      `json:"uuid"`
	LongID         string      `json:"longId"`
	SubmissionUUID string      `json:"submissionUuid"`
	ReceiptNumber  string      `json:"receiptNumber"`
	DateTimeIssued string      `json:"dateTimeIssued"`
	Status         string      `json:"status"`
	TotalAmount    eta.Amount  `json:"totalAmount"`
	Errors         []StepError `json:"errors"`
}

// Metadata pages a list.
type Metadata struct {
	TotalPages int `json:"totalPages"`
	TotalCount int `json:"totalCount"`
}

// Submission is one submission's state and a page of its receipts.
type Submission struct {
	Status              string    `json:"status"` // InProgress, Valid, Invalid
	ReceiptsCount       int       `json:"receiptsCount"`
	InvalidReceiptCount int       `json:"invalidReceiptCount"`
	Receipts            []Summary `json:"receipts"`
	Metadata            Metadata  `json:"metadata"`
}

// GetSubmission fetches page pageNo (from 1) of a submission. It is where ETA
// reports validation errors.
func GetSubmission(ctx context.Context, c *eta.Client, submissionUUID string, pageNo, pageSize int) (*Submission, error) {
	var out Submission
	path := fmt.Sprintf("/api/v1/receiptsubmissions/%s/details?PageNo=%d&PageSize=%d", url.PathEscape(submissionUUID), pageNo, pageSize)
	if err := c.Do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out.Receipts == nil {
		return nil, errNoList
	}
	return &out, nil
}

// errNoList keeps an unexpected answer from reading as "nothing there".
var errNoList = errors.New("ETA's answer holds no receipt list")

// SearchQuery filters Search and Recent; empty fields are not sent. UUID,
// SubmissionUUID, ReceiptNumber and Status apply to Recent; FreeText and the
// dates to Search.
type SearchQuery struct {
	UUID, SubmissionUUID, ReceiptNumber string
	Status                              string
	FreeText                            string
	Direction                           string // Submitted or Received
	IssuedFrom, IssuedTo                time.Time
	ReceivedFrom, ReceivedTo            time.Time
	DocumentTypeCode, PosSerialNumber   string
	PageNo, PageSize                    int
}

// SearchPage is one page of Search or Recent.
type SearchPage struct {
	Receipts []Summary `json:"receipts"`
	Metadata Metadata  `json:"metadata"`
}

func (q SearchQuery) values() url.Values {
	v := url.Values{}
	for k, s := range map[string]string{"Uuid": q.UUID, "SubmissionUuid": q.SubmissionUUID, "ReceiptNumber": q.ReceiptNumber,
		"Status": q.Status, "FreeText": q.FreeText, "Direction": q.Direction, "DocumentTypeCode": q.DocumentTypeCode,
		"PosSerialNumber": q.PosSerialNumber} {
		if s != "" {
			v.Set(k, s)
		}
	}
	for k, t := range map[string]time.Time{"DateTimeIssuedFrom": q.IssuedFrom, "DateTimeIssuedTo": q.IssuedTo,
		"DateTimeReceivedFrom": q.ReceivedFrom, "DateTimeReceivedTo": q.ReceivedTo} {
		if !t.IsZero() {
			v.Set(k, t.UTC().Format("2006-01-02T15:04:05Z"))
		}
	}
	for k, n := range map[string]int{"PageNo": q.PageNo, "PageSize": q.PageSize} {
		if n > 0 {
			v.Set(k, strconv.Itoa(n))
		}
	}
	return v
}

func list(ctx context.Context, c *eta.Client, path string, q SearchQuery) (*SearchPage, error) {
	var out SearchPage
	if err := c.Do(ctx, http.MethodGet, path+"?"+q.values().Encode(), nil, &out); err != nil {
		return nil, err
	}
	if out.Receipts == nil {
		return nil, errNoList
	}
	return &out, nil
}

// Search looks through recent receipts. Calls are spaced by
// eta.Options.SearchInterval.
func Search(ctx context.Context, c *eta.Client, q SearchQuery) (*SearchPage, error) {
	if err := c.WaitSearch(ctx); err != nil {
		return nil, err
	}
	return list(ctx, c, "/api/v1/receipts/search", q)
}

// Recent lists recently issued and received receipts.
func Recent(ctx context.Context, c *eta.Client, q SearchQuery) (*SearchPage, error) {
	return list(ctx, c, "/api/v1/receipts/recent", q)
}

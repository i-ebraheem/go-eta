package invoice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/i-ebraheem/go-eta"
)

// Client-side batch limits. The SDK publishes no numeric limit for document
// count or size (ETA answers 400 MaximumSizeExceeded with the limit in the
// error details), so keep batches small and conservative.
const (
	MaxDocumentsPerSubmission = 100
	MaxSubmissionBytes        = 4 << 20 // 4 MB, the whole request
)

const envelopeStart, envelopeEnd = `{"documents":[`, `]}`

// Submit sends a batch of documents. Each element must be the final JSON of
// one document (including signatures) and is sent byte for byte.
func Submit(ctx context.Context, c *eta.Client, docs [][]byte) (*SubmissionResult, error) {
	if len(docs) == 0 {
		return nil, errors.New("nothing to submit")
	}
	if len(docs) > MaxDocumentsPerSubmission {
		return nil, fmt.Errorf("at most %d documents per submission", MaxDocumentsPerSubmission)
	}
	size := len(envelopeStart) + len(envelopeEnd) + len(docs) - 1
	for _, d := range docs {
		size += len(d)
	}
	if size > MaxSubmissionBytes {
		return nil, fmt.Errorf("submission is %d bytes; the limit is %d", size, MaxSubmissionBytes)
	}
	// Concatenate: json.Marshal would re-escape the signed documents.
	req := make([]byte, 0, size)
	req = append(req, envelopeStart...)
	for i, d := range docs {
		if !json.Valid(d) {
			return nil, fmt.Errorf("document %d is not valid JSON", i)
		}
		if i > 0 {
			req = append(req, ',')
		}
		req = append(req, d...)
	}
	req = append(req, envelopeEnd...)
	var out SubmissionResult
	if err := c.Do(ctx, http.MethodPost, "/api/v1/documentsubmissions", req, &out); err != nil {
		return nil, err
	}
	if out.SubmissionUUID == "" {
		out.SubmissionUUID = out.SubmissionID
	}
	return &out, nil
}

// SubmissionResult is the response of POST /api/v1/documentsubmissions.
type SubmissionResult struct {
	// The SDK documents submissionUUID; some deployments return submissionId.
	SubmissionUUID    string `json:"submissionUUID"`
	SubmissionID      string `json:"submissionId"`
	AcceptedDocuments []struct {
		UUID       string `json:"uuid"`
		LongID     string `json:"longId"`
		InternalID string `json:"internalId"`
		HashKey    string `json:"hashKey"`
	} `json:"acceptedDocuments"`
	RejectedDocuments []struct {
		InternalID string          `json:"internalId"`
		Error      eta.ErrorDetail `json:"error"`
	} `json:"rejectedDocuments"`
}

// DocumentDetails is the subset of a document's details used here.
type DocumentDetails struct {
	UUID                     string  `json:"uuid"`
	SubmissionUUID           string  `json:"submissionUUID"`
	LongID                   string  `json:"longId"`
	InternalID               string  `json:"internalId"`
	Status                   string  `json:"status"` // Submitted, Valid, Invalid, Rejected, Cancelled
	DocumentStatusReason     string  `json:"documentStatusReason"`
	DateTimeIssued           string  `json:"dateTimeIssued"`
	DateTimeReceived         string  `json:"dateTimeReceived"`
	CancelRequestDate        *string `json:"cancelRequestDate"`
	RejectRequestDate        *string `json:"rejectRequestDate"`
	CancelRequestDelayedDate *string `json:"cancelRequestDelayedDate"`
	DeclineCancelRequestDate *string `json:"declineCancelRequestDate"`
	RejectRequestDelayedDate *string `json:"rejectRequestDelayedDate"`
	DeclineRejectRequestDate *string `json:"declineRejectRequestDate"`
	ValidationResults        *struct {
		Status          string `json:"status"`
		ValidationSteps []struct {
			Name   string           `json:"name"`
			Status string           `json:"status"`
			Error  *eta.ErrorDetail `json:"error"`
		} `json:"validationSteps"`
	} `json:"validationResults"`
	PublicURL string `json:"publicUrl"`
}

// Errors lists the findings of the failed validation steps, naming the step
// in each message.
func (d *DocumentDetails) Errors() []eta.FieldError {
	var out []eta.FieldError
	if d.ValidationResults == nil {
		return out
	}
	for _, s := range d.ValidationResults.ValidationSteps {
		if !strings.EqualFold(s.Status, "Invalid") || s.Error == nil {
			continue
		}
		for _, e := range fieldErrors(*s.Error) {
			if s.Name != "" {
				e.Message = s.Name + ": " + e.Message
			}
			out = append(out, e)
		}
	}
	return out
}

// GetDetails fetches a document's status and validation results.
func GetDetails(ctx context.Context, c *eta.Client, uuid string) (*DocumentDetails, error) {
	var out DocumentDetails
	if err := c.Do(ctx, http.MethodGet, "/api/v1.0/documents/"+url.PathEscape(uuid)+"/details", nil, &out); err != nil {
		return nil, err
	}
	if out.Status == "" {
		return nil, errors.New("ETA's answer holds no document status")
	}
	return &out, nil
}

// Submission is a submission's state and a page of its documents.
type Submission struct {
	SubmissionID     string `json:"submissionId"`
	DocumentCount    int    `json:"documentCount"`
	DateTimeReceived string `json:"dateTimeReceived"`
	OverallStatus    string `json:"overallStatus"` // in progress, valid, partially valid, invalid
	DocumentSummary  []struct {
		UUID       string `json:"uuid"`
		InternalID string `json:"internalId"`
		Status     string `json:"status"`
		LongID     string `json:"longId"`
	} `json:"documentSummary"`
}

// GetSubmission returns a submission's overall status and document summary.
func GetSubmission(ctx context.Context, c *eta.Client, submissionUUID string, pageNo, pageSize int) (*Submission, error) {
	var out Submission
	path := fmt.Sprintf("/api/v1.0/documentsubmissions/%s?pageNo=%d&pageSize=%d", url.PathEscape(submissionUUID), pageNo, pageSize)
	if err := c.Do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out.DocumentSummary == nil {
		return nil, errNoList
	}
	return &out, nil
}

// errNoList keeps an unexpected answer from reading as "nothing there".
var errNoList = errors.New("ETA's answer holds no result list")

// Cancel asks ETA to cancel an issued document (status "cancelled").
func Cancel(ctx context.Context, c *eta.Client, uuid, reason string) error {
	return setState(ctx, c, uuid, "cancelled", reason)
}

// Reject rejects a received document (receiver side; not used for issuing).
func Reject(ctx context.Context, c *eta.Client, uuid, reason string) error {
	return setState(ctx, c, uuid, "rejected", reason)
}

func setState(ctx context.Context, c *eta.Client, uuid, status, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return errors.New("a reason is required")
	}
	payload, err := json.Marshal(map[string]string{"status": status, "reason": reason})
	if err != nil {
		return err
	}
	return c.Do(ctx, http.MethodPut, "/api/v1.0/documents/state/"+url.PathEscape(uuid)+"/state", payload, nil)
}

// Summary is a document as listed by Search and Recent.
type Summary struct {
	UUID           string `json:"uuid"`
	SubmissionUUID string `json:"submissionUUID"`
	LongID         string `json:"longId"`
	InternalID     string `json:"internalId"`
	TypeName       string `json:"typeName"`
	Status         string `json:"status"`
	DateTimeIssued string `json:"dateTimeIssued"`
	IssuerID       string `json:"issuerId"`
	ReceiverName   string `json:"receiverName"`
	Total          any    `json:"total"`
}

// Recent lists documents issued or received in the last 30 days (deprecated
// by ETA in favour of documents/search; kept for diagnostics).
func Recent(ctx context.Context, c *eta.Client, pageNo, pageSize int) ([]Summary, error) {
	var out struct {
		Result []Summary `json:"result"`
	}
	if err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/api/v1.0/documents/recent?pageNo=%d&pageSize=%d", pageNo, pageSize), nil, &out); err != nil {
		return nil, err
	}
	if out.Result == nil {
		return nil, errNoList
	}
	return out.Result, nil
}

// DeclineCancellation objects, as the receiver, to the issuer's cancellation.
func DeclineCancellation(ctx context.Context, c *eta.Client, uuid string) error {
	// The path's spelling is ETA's.
	return c.Do(ctx, http.MethodPut, "/api/v1.0/documents/state/"+url.PathEscape(uuid)+"/decline/cancelation", nil, nil)
}

// DeclineRejection objects, as the issuer, to the receiver's rejection.
func DeclineRejection(ctx context.Context, c *eta.Client, uuid string) error {
	return c.Do(ctx, http.MethodPut, "/api/v1.0/documents/state/"+url.PathEscape(uuid)+"/decline/rejection", nil, nil)
}

// Raw fetches a document as submitted, with ETA's additions.
func Raw(ctx context.Context, c *eta.Client, uuid string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.Do(ctx, http.MethodGet, "/api/v1.0/documents/"+url.PathEscape(uuid)+"/raw", nil, &out)
	if err == nil && len(out) == 0 {
		err = errors.New("ETA's answer holds no document")
	}
	return out, err
}

// PDF fetches a document's printout.
func PDF(ctx context.Context, c *eta.Client, uuid string) ([]byte, error) {
	out, err := c.DoRaw(ctx, http.MethodGet, "/api/v1.0/documents/"+url.PathEscape(uuid)+"/pdf", nil, "application/pdf, application/octet-stream")
	if err == nil && len(out) == 0 {
		err = errors.New("ETA's answer holds no document")
	}
	return out, err
}

// SearchEnd is the continuation token ETA returns on the last page.
const SearchEnd = "EndofResultSet"

// SearchQuery filters Search. ETA requires one pair of dates, at most 30 days
// apart.
type SearchQuery struct {
	IssueFrom, IssueTo           time.Time
	SubmissionFrom, SubmissionTo time.Time
	InternalID, UUID             string
	Status, DocumentType         string
	Direction                    string // Sent or Received
	PageSize                     int
	ContinuationToken            string // "" for the first page
}

// SearchPage is one page of a search.
type SearchPage struct {
	Result   []Summary `json:"result"`
	Metadata struct {
		ContinuationToken string `json:"continuationToken"`
	} `json:"metadata"`
}

// Search lists documents, newest first. Calls are spaced by
// eta.Options.SearchInterval.
func Search(ctx context.Context, c *eta.Client, q SearchQuery) (*SearchPage, error) {
	v := url.Values{}
	set := func(k, s string) {
		if s != "" {
			v.Set(k, s)
		}
	}
	date := func(k string, t time.Time) {
		if !t.IsZero() {
			v.Set(k, t.UTC().Format("2006-01-02T15:04:05"))
		}
	}
	date("issueDateFrom", q.IssueFrom)
	date("issueDateTo", q.IssueTo)
	date("submissionDateFrom", q.SubmissionFrom)
	date("submissionDateTo", q.SubmissionTo)
	set("internalID", q.InternalID)
	set("uuid", q.UUID)
	set("status", q.Status)
	set("documentType", q.DocumentType)
	set("direction", q.Direction)
	set("continuationToken", q.ContinuationToken)
	if q.PageSize > 0 {
		v.Set("pageSize", strconv.Itoa(q.PageSize))
	}
	if err := c.WaitSearch(ctx); err != nil {
		return nil, err
	}
	var out SearchPage
	if err := c.Do(ctx, http.MethodGet, "/api/v1.0/documents/search?"+v.Encode(), nil, &out); err != nil {
		return nil, err
	}
	if out.Result == nil {
		return nil, errNoList
	}
	return &out, nil
}

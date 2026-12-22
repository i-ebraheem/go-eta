// Package queue submits documents to ETA and follows their status over rows
// the application stores. It owns no tables, transactions or goroutines: the
// application inserts rows (inside its own transactions) and calls
// Runner.RunOnce on its own schedule. It has only been tested against fakes.
package queue

import (
	"context"
	"errors"
	"time"

	"github.com/i-ebraheem/go-eta"
)

// Status is a row's place in its lifecycle: Pending, then Submitted, then
// Valid, Invalid, Rejected or Cancelled.
type Status string

// Statuses. Invalid covers documents refused at submission or by validation;
// Rejected is a rejection reported by ETA after acceptance (by the receiver).
const (
	Pending   Status = "pending"
	Submitted Status = "submitted"
	Valid     Status = "valid"
	Invalid   Status = "invalid"
	Rejected  Status = "rejected"
	Cancelled Status = "cancelled"
)

// Codes of the FieldErrors the runner itself records.
const (
	CodeTooLarge     = "too_large"     // the document alone exceeds the limit
	CodeRefused      = "refused"       // ETA answered 400 or 413 for it alone
	CodeRejected     = "rejected"      // refused in the answer without a reason
	CodeAuth         = "auth"          // credentials or access refused
	CodeRateLimited  = "rate_limited"  //
	CodeDuplicate    = "duplicate"     //
	CodeUnavailable  = "unavailable"   // network failure or server error
	CodeMissing      = "missing"       // the answer did not mention the row
	CodeLookupFailed = "lookup_failed" //
	CodeStatusFailed = "status_failed" //
	CodePrepare      = "prepare_failed"
	CodeHeld         = "held" // Prepare reported a problem of every row
)

// ErrNotFound is what a Lookuper returns when ETA does not have the document.
// It is the only lookup answer that leads to sending again.
var ErrNotFound = errors.New("eta does not have the document")

// Hold marks a Prepare error that concerns every row, such as a signer that
// cannot sign: the runner defers the row, prepares no other in that pass and
// still sends the rows that already have a body. It never makes a row Invalid.
// Hold(nil) is nil.
func Hold(err error) error {
	if err == nil {
		return nil
	}
	return &holdError{err}
}

type holdError struct{ err error }

func (h *holdError) Error() string { return h.err.Error() }
func (h *holdError) Unwrap() error { return h.err }

// ErrBusy is returned by RunOnce while another pass of the Runner is running.
var ErrBusy = errors.New("a queue pass is already running")

// Item is one stored row. Body is nil until the document has been built; once
// stored it is resent unchanged. An application that rebuilds a refused row
// must give it a clean state: Pending, no Body, zero Attempts.
type Item struct {
	ID             string
	Status         Status
	Body           []byte
	Attempts       int       // sends that may have reached ETA
	NextAttempt    time.Time // zero means now
	UUID           string
	LongID         string
	SubmissionUUID string
}

// Update is what the runner asks the store to write. Status, Attempts,
// NextAttempt and Errors are always written; Body, UUID, LongID and
// SubmissionUUID only when non-empty. Body must be stored byte for byte.
type Update struct {
	Status         Status
	Attempts       int
	NextAttempt    time.Time
	Errors         []eta.FieldError // why it is invalid or deferred
	Body           []byte
	UUID           string
	LongID         string
	SubmissionUUID string
	Checked        bool // ETA reported on the document in this update
	At             time.Time
}

// Store is the application's table. It is never called while the runner has
// an HTTP request in flight.
type Store interface {
	// Due returns up to limit Pending rows, oldest first. In Ordered mode it
	// must include rows whose NextAttempt is in the future, in chain order. In
	// unordered mode it should leave them out, so they do not fill the limit.
	Due(ctx context.Context, limit int) ([]Item, error)
	// ToPoll returns up to limit rows to ask ETA about, longest unchecked
	// first: the Submitted ones, plus any Valid or Cancelled ones the
	// application still watches for later rejection or cancellation. The
	// polling window is the store's decision.
	ToPoll(ctx context.Context, limit int) ([]Item, error)
	// Save writes u to row id. It must be durable when it returns: the runner
	// records a send before making it.
	Save(ctx context.Context, id string, u Update) error
}

// Result is ETA's answer for one submitted item.
type Result struct {
	ID             string
	Accepted       bool // false means refused for good
	UUID           string
	LongID         string
	SubmissionUUID string
	Errors         []eta.FieldError
}

// State is what ETA reports about a document. An empty Status means unknown.
type State struct {
	Status         Status
	UUID           string
	LongID         string
	SubmissionUUID string
	Errors         []eta.FieldError
}

// Transport talks to ETA for one kind of document. Failed calls should return
// an *eta.APIError when ETA answered; any other error is treated as a network
// failure.
type Transport interface {
	// Submit sends the stored bodies in one request. Items it does not mention
	// in the results are retried later.
	Submit(ctx context.Context, items []Item) ([]Result, error)
	// Status asks about an accepted document.
	Status(ctx context.Context, item Item) (State, error)
}

// Lookuper is an optional Transport capability: finding out whether an earlier
// send of a row arrived. It returns ErrNotFound only when ETA does not have it.
// The runner asks before resending, and before marking a row Invalid when ETA
// refuses one that an earlier send may have delivered.
type Lookuper interface {
	Lookup(ctx context.Context, item Item) (State, error)
}

// Limits bounds one submission request.
type Limits struct {
	Count    int // documents
	Bytes    int // whole request body
	Envelope int // bytes of the request around the documents, without commas
}

// Limiter is an optional Transport capability declaring its Limits.
type Limiter interface {
	Limits() Limits
}

// Change is a status transition made during a pass.
type Change struct {
	ID       string
	From, To Status
}

// Report summarises one pass.
type Report struct {
	Changes  []Change
	Sent     int     // items put into submission requests
	Polled   int     // status answers received
	Deferred int     // rows put off to a later pass
	Failures []error // ETA, network and Prepare failures behind deferrals
}

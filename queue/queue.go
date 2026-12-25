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

// ErrBusy is returned by RunOnce, Submit and Refresh while another pass of the
// Runner is running.
var ErrBusy = errors.New("a queue pass is already running")

// Phase is how far a request to cancel or reject a valid document has gone.
type Phase string

// Phases. A requested cancellation or rejection can still be declined by the
// other party; only a final one changes the row's Status.
const (
	PhaseNone      Phase = ""
	PhaseRequested Phase = "requested"
	PhaseDeclined  Phase = "declined"
	PhaseFinal     Phase = "final"
)

// Request is a cancellation (by the issuer) or a rejection (by the receiver).
type Request struct {
	Phase   Phase
	At      time.Time // when it was requested; zero when unknown
	FinalAt time.Time // when it takes effect unless declined; zero when unknown
}

// Item is one stored row. Body is nil until the document has been built; once
// stored it is resent unchanged (but see Runner.RebuildUnsent). An application
// that rebuilds a refused row must give it a clean state: Pending, no Body,
// zero Attempts.
//
// Attempts above zero on a Pending row means ETA may hold the document. An
// application may dequeue or locally cancel a row, in one transaction, only if
// it is Pending, unclaimed and Attempts is zero. Without a Claimer it must also
// make sure that no pass is running.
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
// SubmissionUUID only when non-empty; Cancellation and Rejection only when
// Checked. Body must be stored byte for byte.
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
	Cancellation   Request
	Rejection      Request
	At             time.Time
	// Owner and ClaimUntil are zero unless the Store is a Claimer. With an
	// Owner, write only if the row's claim is still that owner's, and return
	// ErrClaimLost otherwise. A non-zero ClaimUntil keeps the claim until
	// then; zero releases it.
	Owner      string
	ClaimUntil time.Time
}

// ErrClaimLost is what Store.Save returns, having written nothing, when the
// claim is no longer the Update's Owner's: another owner has the row, or it was
// released, or the row is gone.
var ErrClaimLost = errors.New("the row's claim was lost")

// Claimer is an optional Store capability that lets several processes, or
// several Runners, work on one table. The runner claims each row before it
// looks it up, prepares it or sends it. Polling takes no claim: a Save without
// an Owner comes from polling and is never meant for a Pending row.
//
// A claim is live until its time passes. Keep every Claimer on one clock. A
// Claimer store's Due in Ordered mode must still return the rows others have
// claimed, or later receipts would overtake them.
type Claimer interface {
	// Claim atomically takes row id for owner until the given time, if the row
	// is Pending and not claimed by a live other owner. It returns the row as
	// it is now, or false when the row was not taken.
	Claim(ctx context.Context, id, owner string, until time.Time) (Item, bool, error)
	// Release gives back owner's claim on row id and changes nothing else. It
	// does nothing when the claim is not owner's.
	Release(ctx context.Context, id, owner string) error
}

// Store is the application's table. It is never called while the runner has
// an HTTP request in flight.
type Store interface {
	// Due returns up to limit Pending rows, oldest first. In Ordered mode it
	// must include rows whose NextAttempt is in the future, in chain order. In
	// unordered mode it should leave them out, so they do not fill the limit.
	Due(ctx context.Context, limit int) ([]Item, error)
	// ToPoll returns up to limit rows to ask ETA about: the Submitted ones,
	// plus any Valid or Cancelled ones the application still watches for later
	// rejection or cancellation. The polling window is the store's decision;
	// watch a row with a requested cancellation or rejection until that is
	// settled.
	//
	// Every such row must get its turn. Leave out rows whose NextAttempt is in
	// the future and order the rest by when they were last saved, oldest first.
	// A failed status check is saved without Checked, so ordering by the last
	// check alone lets failing rows fill the limit and keep newer ones waiting
	// for good.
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
	Cancellation   Request
	Rejection      Request
}

// Transport talks to ETA for one kind of document. Failed calls should return
// an *eta.APIError when ETA answered; any other error is treated as a network
// failure.
type Transport interface {
	// Submit sends the stored bodies in one request. Items it does not mention
	// in the results are retried later.
	//
	// With an error, the results may hold items the Transport refused itself
	// and did not put in the request. The runner settles those that are not
	// Accepted as refused, without counting this attempt, and ignores the
	// rest; every other item is treated as part of the failed request.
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

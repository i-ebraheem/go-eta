# queue

## Overview
Submits documents to ETA and follows their status over rows the application stores. The package owns no tables, transactions or goroutines: the application inserts rows and calls `Runner.RunOnce` on its own schedule. It has only been tested against fakes. [queue.go:package doc]

`queue.go` holds the types and contracts, `runner.go` the pass logic. Transports for this package live with [invoice](../invoice/CLAUDE.md) and [receipt](../receipt/CLAUDE.md).

## Interface
- `Runner`: `RunOnce` (send what is due, then poll), `Submit` (send these rows), `Refresh` (poll these rows). Fields set behaviour: `Store`, `Transport`, `Prepare`, `Ordered`, `RebuildUnsent`, `ClaimFor`, `Limits`, `Now`, limits and delays. Zero means the default. [runner.go:Runner]
- `Store` (application's table): `Due`, `ToPoll`, `Save`. Optional `Claimer`: `Claim`, `Release`. [queue.go:Store, Claimer]
- `Transport`: `Submit`, `Status`. Optional `Lookuper` (`Lookup`) and `Limiter` (`Limits`). [queue.go:Transport, Lookuper, Limiter]
- Data: `Item`, `Update`, `Result`, `State`, `Limits`, `Change`, `Report`, `Request`, `Phase`. [queue.go]
- `Status`: `Pending`, `Submitted`, `Valid`, `Invalid`, `Rejected`, `Cancelled`. [queue.go:Status]
- `Code*` constants: codes of the `FieldError`s the runner records. [queue.go:CodeTooLarge..CodeHeld]
- `Hold(err)` marks a `Prepare` error that concerns every row. Errors: `ErrNotFound`, `ErrBusy`, `ErrClaimLost`. [queue.go]

## Invariants

### Sending
- The body and `Attempts+1` are saved before the request. `Save` must be durable on return and keep `Body` byte for byte. [runner.go:pass.submit, queue.go:Store]
- A pending row with `Attempts > 0` is looked up before it is resent (when the transport is a `Lookuper`). Only `ErrNotFound` leads to sending again; a failed lookup defers and never invalidates. [runner.go:pass.collect]
- A refusal of a row that an earlier send may have delivered is confirmed by lookup before the row becomes `Invalid` (when the transport is a `Lookuper`). [runner.go:pass.refuse]
- A 400 or 413 for a batch of several rows undoes their attempt and resends them one by one. When only one row was really in the request, it is refused itself. [runner.go:pass.deliver]
- With an error, `Transport.Submit` may return refusals of items it left out of the request. Those rows are settled as refused and take no part in the failed batch (no deferral, resend or backoff), and this attempt is not counted: a first send becomes `Invalid` without a lookup, an earlier one is confirmed by lookup. Accepted results that come with an error are ignored. [queue.go:Transport, runner.go:pass.settleRefused]
- A rate limit or refused access met by such a lookup concerns every row, like one met by the request. [runner.go:pass.deliver]
- `Attempts` is not counted when ETA certainly did not take the request, or for a row the transport left out of a failed one. A crash, an ended context or a failed `Save` can leave such a row counted, and it is then looked up like a sent one. [runner.go:Runner.classify, failure.undelivered, pass.settleRefused]
- Auth and rate-limit failures (429 and 503) concern every row: unordered runs defer the remaining rows too, and `RunOnce` skips polling. A network or other 5xx failure of a submit stops sending but not polling; a failed lookup of that kind defers only its row, or in `Ordered` ends the list. [runner.go:pass.send, failure.holdsAll]
- `Prepare` returning `eta.FieldErrors` makes the row `Invalid`; other errors defer it. Wrap settings and signer problems in `Hold`: no other row is prepared in that pass. [runner.go:pass.collect]
- A document too large for one request becomes `Invalid`. A row the answer leaves out, or accepts without a UUID, is deferred. A row found by lookup takes ETA's status and is not resent. [runner.go:pass.collect, pass.deliver, pass.found]
- `Ordered` (receipt chain): sending stops at the first row not yet due, not claimed by this pass, or deferred. A row marked `Invalid` does not stop it. A refused row of a failed request that is left pending does: later rows of a split batch are not resent. [runner.go:pass.collect, pass.send, pass.deliver]
- `RebuildUnsent` calls `Prepare` again only while `Attempts == 0`; `Prepare` must ignore `Item.Body`. It needs `Prepare` and is refused with `Ordered`. [runner.go:Runner.begin, pass.collect]

### Store contract
- `Save` always writes `Status`, `Attempts`, `NextAttempt`, `Errors` (zero values included), and keeps `At`, which `ToPoll` orders by; `Body`, `UUID`, `LongID`, `SubmissionUUID` only when non-empty; `Cancellation`, `Rejection` only when `Checked`. [queue.go:Update]
- `Due` returns pending rows oldest first. Ordered stores include future and claimed rows, in chain order; unordered stores leave future rows out. [queue.go:Store, Claimer]
- `ToPoll` returns `Submitted` rows, plus `Valid` or `Cancelled` ones still watched, and any with a requested cancellation or rejection until it is settled. It leaves out rows with a future `NextAttempt` and orders by last save, oldest first, so failing rows do not starve newer ones. [queue.go:Store]
- The application may, in one transaction, delete or locally cancel a row only if it is pending, unclaimed and `Attempts == 0` (without a `Claimer`, also only while no pass runs). A refused row being rebuilt is reset to pending, no body, zero attempts. [queue.go:Item]
- Only a final cancellation or rejection changes `Status`; `Phase` carries the earlier steps. [queue.go:Phase]

### Concurrency and claims
- One pass per `Runner` at a time, else `ErrBusy`. Only a `Claimer` store protects rows shared by several runners or processes. [runner.go:Runner.begin]
- With a `Claimer`, rows are claimed before lookup, prepare or send; polling takes no claim. A `Save` with `Owner` must write only while the claim is that owner's, else return `ErrClaimLost`. [runner.go:pass.claim, pass.save; queue.go:Update]
- `Claim` is atomic, takes only a pending row without another owner's live claim, and returns the row as it is now. `Release` acts only on the owner's claim. In `Save`, a zero `ClaimUntil` releases the claim. All claimers share one clock. [queue.go:Claimer, queue.go:Update]
- `Submit` needs a `Claimer`, uses only the item IDs, and is refused with `Ordered`. [runner.go:Runner.Submit]
- `ClaimFor` (default 10 min) must stay well above the longest request. A claim on a row whose send outcome was not saved is left to expire, not released. [runner.go:Runner.ClaimFor, pass.release]

## Side Effects
- Writes rows through `Store.Save` and takes/releases claims. Saves and releases ignore context cancellation so answers already received are kept. [runner.go:pass.save, pass.release]
- Network calls only through `Transport` (and `Lookup`); `Prepare` is application code that may sign. The `Store` is not called while a request is in flight. [queue.go:Store]
- Sleeps between status and lookup calls (`StatusInterval`, default 500 ms). [runner.go:pass.pace]
- ETA and network failures go to the rows and `Report.Failures`; the returned error is for store failures, an ended context, bad configuration or `ErrBusy`. [runner.go:Runner.RunOnce]

Defaults: 500 due rows and 20 status polls per pass; request limits from `Runner.Limits`, else the transport's `Limits`, else 100 documents and 1,500,000 bytes; poll after 30 s; retry 60 s; auth delay 15 min; backoff 1 min doubling to 1 h. [runner.go:Runner, Runner.limits]

## Verification
- Run: `go test ./queue/...`

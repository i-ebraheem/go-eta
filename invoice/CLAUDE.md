# invoice

## Overview
Builds, signs, submits and reads ETA e-invoices and credit and debit notes, domestic and export. Tested against fakes and official SDK samples only, not against the real ETA [document.go:package].

Flow: `Build` -> `Sign` -> store `Signed.Body` -> `Submit` (usually through `Transport` and [queue](../queue/CLAUDE.md)).

## Interface
Build and sign:
- `Input`, `LineInput`, `TaxInput` -> `Build` -> `*Document`; returns every problem as `eta.FieldErrors` with the `Code*` constants [build.go:Build]
- `ValidateIssuer(issuer, activityCode)` checks issuer settings ahead of a run [build.go:ValidateIssuer]
- `Document` and its parts; `Type*` and `Version10`/`Version09` constants; `(*Document).Marshal` [document.go:Document]
- `Sign(ctx, signer, doc, now, opts...)` -> `Signed{Body, Hash}`; `Hash(body)`; `ErrCertExpired`, `ErrCertNotYetValid` [sign.go:Sign]. Uses [signer](../signer/CLAUDE.md) and [cades](../cades/CLAUDE.md).

ETA calls [api.go]:
- Send: `Submit(ctx, client, docs)` -> `SubmissionResult`
- Read: `GetDetails` (`DocumentDetails.Errors()` lists failed validation steps), `GetSubmission`, `Search` (`SearchQuery`, `SearchEnd`), `Recent` (deprecated by ETA), `Raw`, `PDF`
- State: `Cancel` (issuer), `Reject` (receiver), `DeclineCancellation` (receiver), `DeclineRejection` (issuer)

Queue adapter:
- `Transport{Client, Now}` implements `queue.Transport`, `queue.Lookuper`, `queue.Limiter`; row codes `CodeBadBody`, `CodeDuplicateInternalID` [transport.go:Transport]

Tax arithmetic lives in [internal/taxcalc](../internal/taxcalc/CLAUDE.md).

## Invariants
Bytes:
- Never re-marshal a stored body. `Submit` concatenates the documents byte for byte, since `json.Marshal` would re-escape signed JSON [document.go:Marshal, api.go:Submit]
- JSON field names and struct order follow ETA's samples, and the signature covers the canonical form in document order [document.go:Document, sign.go:Sign]

Amounts:
- All `Document` amounts are EGP, except `UnitValue.AmountSold` (the foreign unit price). `eta.Amount` rounds to 5 decimals, half away from zero [build.go:Build]
- `ExtraDiscount` comes off after tax; a discount that should reduce tax goes on the lines [build.go:Input]
- `LineInput.Net` and `TaxInput.Amount` (booked values) win over computed ones; on a foreign line, or more than 0.01 off, `Build` fails [build.go:Build, ../internal/taxcalc/taxcalc.go:Booked]. A booked net adjusts the discount, or the sales total, so no discount is negative
- A line may set `DiscountRate` or `DiscountAmount`, not both; it needs taxes or `NoTax`, never both [build.go:Build]
- T2's base includes T3 for invoices (`T2IncludesT3: true`), unlike receipts [build.go:Build]

Documents:
- Country codes are two letters A to Z and the currency three, after upper-casing (the currency is trimmed too); `ValidateIssuer` upper-cases the country as `Build` does [build.go:letters]
- Notes (C, D, ec, ed) need `References` (ETA UUIDs); other types refuse them [build.go:Build]
- Exports need a type F receiver outside EG, an issuer in EG, line weights and `ServiceDeliveryDate`; domestic lines refuse weights [build.go:export]
- A type P receiver needs ID and name from `Input.PersonIDThreshold` (zero means 25,000 EGP, `PersonIDThresholdEGP`; inclusive) unless `NoPersonIDCheck` [build.go:Build]
- Return issuer setting errors from a queue's `Prepare` wrapped in `queue.Hold`; plain `eta.FieldErrors` make the row `Invalid` for good [build.go:ValidateIssuer]
- Version 0.9 is left unsigned; nothing restricts it to pre-production [sign.go:Sign, document.go:Version09]
- The certificate is checked against `now` before the key is used [sign.go:Sign]

Submission and status:
- At most 100 documents and 4 MB per request. These are conservative client limits; the SDK publishes none [api.go:MaxDocumentsPerSubmission]
- Keep internal IDs unique: ETA answers by internal ID. `Transport.Submit` refuses a repeat within a batch, and returns that refusal (like `CodeBadBody`) even when the request fails, so the row is not taken for sent. A repeat in another batch, or one sent before, is not caught: a `Lookup` can match it to the other row's document when issuer and issue time are the same too [transport.go:Submit]
- A row is `Cancelled` or `Rejected` only once final. While it can still be declined, or after it was, it is `Valid` and `State.Cancellation`/`Rejection` carry the phase [transport.go:request, transport.go:Status]
- Those windows are judged by ETA's clock (`Now` plus `Client.ClockSkew`) [transport.go:etaNow]
- `Lookup` returns `queue.ErrNotFound` only for a complete, well-formed search with no match, or a stored body without a readable internal ID and issue time. Anything inconclusive is an error, which defers the row. `ErrNotFound` leads to resending, so do not widen it [transport.go:Lookup]
- `Lookup` searches 24 h either side of the issue time, at most 20 pages, and accepts only the same internal ID, issuer and exact issue time. A match in any status means the row is not resent; of several, a valid or submitted one wins, and pages are read until one is found or the search ends, so a match of unknown status does not end it early [transport.go:Lookup, transport.go:rank, transport.go:lookupWindow]
- An answer without the expected list, status or content is an error, never "nothing there" [api.go:errNoList, api.go:GetDetails, api.go:Raw]
- The search answer's fields and ETA's indexing delay are not confirmed against the real ETA [transport.go:Lookup]

## Side Effects
- HTTPS calls to ETA through `eta.Client`: `POST /api/v1/documentsubmissions`, `GET`/`PUT` under `/api/v1.0/documents` and `/api/v1.0/documentsubmissions` [api.go]
- `Cancel`, `Reject` and both declines change a document's state at ETA; the first two require a reason [api.go:setState]
- `Search` (and so `Transport.Lookup`) waits for the client's search slot [api.go:Search]
- `Sign` uses the signer's private key [sign.go:Sign]
- `Build`, `ValidateIssuer`, `Marshal` and `Hash` have no side effects.

## Verification
- Run: `go test ./invoice/...`

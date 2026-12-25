# receipt

## Overview
Builds, identifies and submits ETA B2C e-receipts, version 1.2. Follows the SDK and is tested against fakes only, not against the real ETA; `Quirks` holds the points only pre-production can settle [document.go:package]. The response shapes of the API calls are unconfirmed too [api.go].

Flow: `Build` -> store `Built.Body` -> `Submit` (usually through `Transport` and an `Ordered` [queue](../queue/CLAUDE.md)). There is no signing step.

## Interface
Build:
- `Input`, `Line`, `Tax`, `ContractorShare` -> `Build` -> `Built{Doc, UUID, Body, Total}`; returns every problem as `eta.FieldErrors` with the `Code*` constants [build.go:Build]
- `PaymentCash`, `PaymentCashContractor` [build.go:PaymentCash]
- `Document` and its parts; `Kind` (`Sale`, `Return`, `ReturnWithoutReference`); `Quirks` [document.go:Document]
- `UUID(doc, quirks)`, `QR(portal, uuid, issuedAt, total, rin, quirks)` [uuid.go:UUID]
- Limits and windows: `MaxReceiptsPerSubmission`, `MaxSubmissionBytes`, `MaxLines`, `SubmitDeadline`, `CorrectionDeadline`, `ReturnWindow` [document.go:SubmitDeadline]

ETA calls [api.go]:
- `Batch(bodies, quirks)` (the submission JSON, also usable for manual upload), `Submit`
- `GetDetails`, `GetSubmission` (the only source of validation errors), `Raw`, `Search`, `Recent`

Queue adapter:
- `Transport{Client, Quirks}` implements `queue.Transport`, `queue.Lookuper`, `queue.Limiter`; row codes `CodeBadBody`, `CodeDuplicateUUID`, `CodeReasonsUnavailable` [transport.go:Transport]

Tax arithmetic lives in [internal/taxcalc](../internal/taxcalc/CLAUDE.md).

## Invariants
Identity:
- The UUID is the SHA-256 of the canonical serialization with an empty header `uuid`. So any change to content, `PreviousUUID` or `Document` field order changes it [uuid.go:UUID, document.go:Document]
- Store `Built.Body` and send it byte for byte; never re-marshal it [document.go:Marshal, api.go:Batch]
- Strings are cleaned before hashing: quotes, backslashes, control characters (below U+0020, and U+007F) and U+2028/2029 become spaces unless `KeepSpecialCharacters`. New string fields must go through `clean`/`text` or be strictly validated [build.go:clean]
- The zero `Quirks` is the default. A new open point belongs there, not in a changed default [document.go:Quirks]
- The same `Quirks` affect building, hashing, `Batch` and `QR`; give `Transport` the ones used by `Input` [build.go:Build, api.go:Batch]
- The queue must be `Ordered`, so no receipt overtakes the one it names as previous [transport.go:Transport]

Content:
- The seller's country is two letters A to Z and the currency three, after upper-casing (the currency is trimmed too) [build.go:letters]
- `Return` needs `ReferenceUUID`; a `Sale` refuses it; `ReturnWithoutReference` needs `DocumentUseReason` (I or B) and `SalesIssuedAt` [build.go:header]
- 1 to 300 lines; a line needs taxes or `NoTax`, never both. An exempt item is a zero-rate T1 [build.go:line]
- `TaxInclusive` with taxes needs exactly one T1; the unit price sent excludes the tax [build.go:line]
- A discount with a rate above zero has its amount computed; otherwise `Amount` is used as given [build.go:discount]
- T2's base leaves out T3 for receipts, unlike invoices [build.go:line]
- A person buyer needs a 14-digit ID and a name from the threshold in EGP (inclusive). `Input.BuyerIDThreshold` changes the figure and `NoBuyerIDCheck` turns the check off. The default `BuyerIDThresholdEGP` is 25,000; the SDK page says 150,000, and whether ETA's 25,000 notice covers receipts is unconfirmed [document.go:BuyerIDThresholdEGP, build.go:buyer]
- A business buyer always needs a name and a 9-digit registration number other than the seller's; an empty buyer type means a person [build.go:buyer]
- Return seller setting errors from a queue's `Prepare` wrapped in `queue.Hold`; plain `eta.FieldErrors` make the row `Invalid` for good [build.go:Build, ../queue/queue.go:Hold]
- Contractor amount is 0 to the total and the beneficiary pays the rest, so they add up [build.go:shares]
- Never put a patient, doctor or diagnosis in any field of a receipt [build.go:ContractorShare]

Submission and status:
- At most 500 receipts and 1.5 MB per request [api.go:Batch]
- Submit, correction and return windows are not enforced; the application watches them [document.go:SubmitDeadline]
- `Lookup` returns `queue.ErrNotFound` only on ETA's 404 or a stored body without a uuid. `ErrNotFound` leads to resending, so do not widen it [transport.go:Lookup]
- An `Invalid` receipt's reasons are read from its submission; if that call fails the status check fails and the row waits [transport.go:state, transport.go:errorsOf]
- A refusal is matched to its row by uuid, or else by a receipt number unique in the batch [transport.go:Submit]
- `Transport.Submit` returns its own refusals (`CodeBadBody`, `CodeDuplicateUUID`) even when the request fails, so those rows are not taken for sent [transport.go:Submit]
- An answer without a status, list or content is an error, never "nothing there" [api.go:errNoList, api.go:GetDetails, api.go:Raw]

## Side Effects
- HTTPS calls to ETA through `eta.Client`: `POST /api/v1/receiptsubmissions`, `GET` under `/api/v1/receipts` and `/api/v1/receiptsubmissions` [api.go]
- `Search` waits for the client's search slot; `Recent` does not [api.go:Search]
- `Build`, `UUID`, `QR` and `Batch` have no side effects.

## Verification
- Run: `go test ./receipt/...`

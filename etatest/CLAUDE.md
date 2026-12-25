# etatest

## Overview
An in-process fake of the ETA identity service and the e-invoicing and e-receipt APIs, for tests. It models what the SDK expects, not the real ETA's behaviour: a passing test here does not confirm behaviour against ETA. [fake.go:package doc]

`fake.go` has the server and invoice routes, `receipts.go` the receipt routes, `cert.go` test certificates. `e2e_test.go` drives [invoice](../invoice/CLAUDE.md), [receipt](../receipt/CLAUDE.md) and [queue](../queue/CLAUDE.md) against it.

## Interface
- `New(Options) (*Server, eta.Endpoints)`: starts the fake; give the endpoints to the client. [fake.go:New]
- `Options`: `TB` (closes the server at test end), `ClientID`, `ClientSecret`, `POS` (expect point-of-sale auth), `TokenTTL` (seconds, default 3600). [fake.go:Options]
- Observe: `Server.TokenCalls`, `Submissions`, `Bodies`, `Cancelled`, `Declined`, `SignatureErrors`, `UUIDFor(internalID)`. [fake.go:Server]
- Control: `Status` (by UUID, default `Valid`), `Reject` (by internal ID or receipt number), `FailNext`, `Down`, `Unindexed`, `LoseResponse`, `CancelCode`, `RevokeTokens`, `ForgetSubmissions`. [fake.go:Server]
- `Certificate(rin, validFor)` and `PFX(rin, password, validFor)`: self-signed RSA-2048 signing certificate shaped like an eSeal. [cert.go]

## Invariants
- Hold `Server.Mu` to read or change fields while requests may be in flight. The handler holds it for each request; `UUIDFor`, `RevokeTokens` and `ForgetSubmissions` lock it themselves, so do not call them while holding it. [fake.go:Server.handle]
- API calls need the latest issued bearer token; an older one gets 401. [fake.go:Server.handle]
- `FailNext` and `Down` affect API calls only, not `/connect/token`. [fake.go:Server.handle]
- A submission body seen before gets 422 with `Retry-After: 600` until `ForgetSubmissions`. [fake.go:Server.duplicate]
- Signed invoices are verified (CAdES-BES over `eta.Serialize`); documents with `documentTypeVersion` `0.9` are not. [fake.go:Server.verify]
- Receipt UUIDs are recomputed and checked, and a repeated UUID is refused. [receipts.go:Server.submitReceipts]
- `Unindexed` hides accepted invoices from `/documents/search` only, and makes every receipt `GET` under `/api/v1/receipts/`, search and recent included, answer 404. [fake.go:Server.search, receipts.go:Server.handleReceipts]
- `LoseResponse` processes the next submission, then drops the connection. [fake.go:Server.submit, receipts.go:Server.submitReceipts]
- Invoice document routes do not check that the UUID exists: an unknown one reads as `Valid`. Receipt routes answer 404. [fake.go:Server.handle, receipts.go:Server.handleReceipts]
- When `invoice` or `receipt` calls a new endpoint, add the route here; unknown paths answer 404. `codes` and `doctypes` have their own fakes in their tests. [fake.go:Server.handle]

## Side Effects
- Listens on a local HTTP port (`httptest`); state is in memory. [fake.go:New]

## Verification
- Run: `go test ./etatest/...`

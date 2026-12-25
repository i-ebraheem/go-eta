# codes

## Overview
ETA code management: registering EGS codes, asking to reuse codes, following those requests, and searching and updating published codes; plus local checks of EGS and GS1 codes. It follows the SDK pages and has been tested only against fakes; none of it is confirmed against the real ETA. The pages give no sample answers, so response types in particular are unconfirmed.

- `codes.go`: package doc, rate limit constants, code formats (no network).
- `api.go`: the ETA calls and their answer parsing.
- [lists](./lists/CLAUDE.md): the SDK's static code lists.

All calls go through `eta.Client` from the [root package](../CLAUDE.md).

## Interface
Local checks, errors are `eta.FieldErrors`:
- `NewEGSCode(rin, internal)`, `ParseEGSCode(code)`: the `EG-<9 digit RIN>-<internal>` form [codes.go:NewEGSCode, codes.go:ParseEGSCode].
- `ValidateGTIN(gtin)`: 8, 12, 13 or 14 digits and the check digit; says nothing about publication [codes.go:ValidateGTIN].
- `Type` (`EGS`, `GS1`); `CodeRequired`, `CodeInvalid`, `CodeCheckDigit` [codes.go:Type, codes.go:CodeRequired].

Writes (path under `/api/v1.0/codetypes`):

| Function | Call | Notes |
| --- | --- | --- |
| `Create(ctx, c, []NewCode)` | POST `/requests/codes` | returns `*CreateResult` [api.go:Create] |
| `RequestReuse(ctx, c, []Reuse)` | PUT `/requests/codeusages` | returns `*CreateResult` [api.go:RequestReuse] |
| `UpdateRequest(ctx, c, id, NewCode)` | PUT `/requests/codes/{id}` | pending requests only [api.go:UpdateRequest] |
| `Update(ctx, c, type, itemCode, CodeUpdate)` | PUT `/{type}/codes/{itemCode}` | published code [api.go:Update] |

Reads:
- `SearchMyRequests(ctx, c, RequestsQuery)` returns `*Page[Request]`; `Status*`, `Request*`, `Ascending`/`Descending` are filter values [api.go:SearchMyRequests].
- `SearchPublished(ctx, c, type, PublishedQuery)` returns `*Page[PublishedCode]` [api.go:SearchPublished].
- `Get(ctx, c, type, itemCode)` returns `*CodeDetails` [api.go:Get].
- `ItemsError`, `ItemFailure`: items refused inside a 200 answer [api.go:ItemsError].

## Invariants
- Invalid input returns `eta.FieldErrors` and nothing is sent; `SearchPublished` and `Get` check the type this way too, and `Get` the item code [api.go:Create, api.go:RequestReuse, api.go:UpdateRequest, api.go:Update, api.go:SearchPublished, api.go:Get].
- A 200 answer is not success by itself. `Create` and `RequestReuse` can return a non-nil result together with `*ItemsError`; items not listed may have been accepted, so check before resending [api.go:ItemsError, api.go:parseCreate].
- The updates report an error object in a 200 answer as `*eta.APIError` with `Status` 200, and a `failedItems` list as `*ItemsError` [api.go:put].
- A 200 answer in none of the known failure shapes, an empty one included, counts as success, since the SDK shows no sample [api.go:parseCreate, api.go:put].
- `CreateResult.PassedCount` is -1 when the answer does not say; `Raw` keeps the answer as received; `ItemFailure.Index` is -1 when unknown [api.go:CreateResult, api.go:parseFailure].
- A search answer of an unexpected shape, an empty body included, is an error rather than an empty page. A bare array and `{"result":…,"metadata":…}` are both accepted, and either may hold an empty list [api.go:Page.UnmarshalJSON, api.go:search].
- `Get` fails on an answer with no details [api.go:Get].
- Item codes are path-escaped, and `""`, `.` and `..` are refused [api.go:codePath].
- Times are sent as UTC to the second; zero times and zero query fields are omitted [api.go:formatTime, api.go:query].
- JSON tags follow the SDK, including uneven casing (`codetype` in reuse, `CodeLookupValue`, `CodeTypeLevelID`). `PublishedCode` and `CodeDetails` differ on purpose [api.go:RequestReuse, api.go:CodeDetails].
- `CodeDetails` is compared with `==`, so its fields must stay comparable [api.go:Get].

## Side Effects
- `Create` and `RequestReuse` open requests that ETA staff must approve; the updates change data held by ETA [api.go:Create, api.go:RequestReuse, api.go:Update].
- Published rate limits are not enforced here: wait `SearchMyRequestsInterval` (5 s) or `SearchPublishedInterval` (10 s) between calls when paging. A faster caller gets a 429 [codes.go:SearchMyRequestsInterval].

## Verification
- Run: `go test ./codes/...` (local `httptest` fakes).

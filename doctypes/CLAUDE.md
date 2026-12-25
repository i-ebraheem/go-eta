# doctypes

## Overview
Reads the document types ETA publishes: versions, JSON and XML schemas, and workflow parameters (time limits for cancelling, rejecting and so on). Read-only. It follows the SDK and has been tested against fakes only. All code is in `doctypes.go`; calls go through `eta.Client` from the [root package](../CLAUDE.md).

## Interface
- `List(ctx, c)`: GET `/api/v1.0/documenttypes`, deactivated types included [doctypes.go:List].
- `Get(ctx, c, id)`: GET `/api/v1.0/documenttypes/{id}`, with workflow parameters; `id` comes from `List` [doctypes.go:Get].
- `GetVersion(ctx, c, id, versionID)`: GET `.../{id}/versions/{versionID}`, returns `*VersionDetail` with `JSONSchema` and `XMLSchema` as decoded bytes [doctypes.go:GetVersion].
- `DocumentType`, `Version`, `VersionDetail`, `Parameter` [doctypes.go:DocumentType, doctypes.go:Parameter].
- `Parameter.ActiveAt(at)`, `DocumentType.ParametersAt(at)`, `DocumentType.ParameterAt(name, at)` [doctypes.go:ParameterAt].
- `Time`: a `time.Time` that reads ETA's date forms [doctypes.go:Time].
- `RejectionTimeLimitHours`: the only parameter name the SDK gives. It gives none for cancellation: read the names from `Get` [doctypes.go:RejectionTimeLimitHours].

## Invariants
- ETA is expected to send `WorkflowParameters` with `Get` only; do not rely on `List` for them [doctypes.go:DocumentType].
- A parameter applies from `ActiveFrom` up to but not including `ActiveTo`; a zero `ActiveTo` means no end [doctypes.go:Parameter.ActiveAt].
- `ParameterAt` compares names without regard to case; of several active ones, the latest `ActiveFrom` wins [doctypes.go:ParameterAt].
- A date without a zone is taken as UTC; absent, null or empty is zero; an unreadable one is an error [doctypes.go:Time.UnmarshalJSON].
- The list is accepted as a bare array or under `result`. Any other answer, including an empty body, is an error rather than an empty list; `[]` is a valid empty list [doctypes.go:list, doctypes.go:List].
- `Get` and `GetVersion` fail when the answer has no `name` [doctypes.go:Get, doctypes.go:GetVersion].
- Version numbers and parameter values are `eta.Amount`; IDs are `int64` [doctypes.go:Version, doctypes.go:Parameter].

## Side Effects
- One GET per call through `eta.Client`, which may fetch a token first and repeats once after a 401. No caching or package state [doctypes.go:List, doctypes.go:Get].

## Verification
- Run: `go test ./doctypes/...` (local `httptest` fake).

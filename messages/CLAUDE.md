# messages

## Overview
Arabic and English text for the `Code` of an `eta.FieldError` from the [root package](../CLAUDE.md): the codes of this module's packages and ITIDA's signature validation codes. The texts do not name the field; show `FieldError.Field` with them where it helps.

- `messages.go`: lookup rules and the module's own codes.
- `signature.go`: ITIDA codes (4040 to 4164, with gaps).

## Interface
- `Arabic(e eta.FieldError) string`: `e.MessageAr` (ETA's own text) when set, else the text of the code, else `e.Message` [messages.go:Arabic].
- `English(e eta.FieldError) string`: the text of the code, else `e.Message` [messages.go:English].

## Invariants
- Every module constant named `Code*` needs a case in `own` with both languages. `TestEveryCodeHasText` parses the module's source to enforce it, and fails on a constant that is not a string literal or a reference to another constant [messages.go:own].
- A code written as a bare string literal, not a `Code*` constant, is invisible to that test: declare a constant. The one in use, `status_reason` from `invoice`, has no text here, so its `Message` (ETA's reason) is shown [messages.go:own, ../invoice/transport.go:Transport.Status].
- Codes are written out as strings so this package does not link the packages that declare them. Do not import them [messages.go:own].
- `own` is consulted before the signature codes [messages.go:lookup].
- `duplicate` has two meanings: with an empty `Field` it is a repeated submission (from [queue](../queue/CLAUDE.md)), with a `Field` a repeated entry in a document [messages.go:lookup].
- A code with the same value in several packages shares one text, so keep that text neutral between them [messages.go:own].
- Signature texts end with what to do: ask the software supplier or the certificate issuer. Use the `software` and `certificate` helpers, except where sending again comes first (`revocationService`, 4153) [signature.go:software, signature.go:certificate].

## Side Effects
- None. Pure functions.

## Verification
- Run: `go test ./messages/...`
- The test reads the whole module's source, so run it after adding a code in any package.

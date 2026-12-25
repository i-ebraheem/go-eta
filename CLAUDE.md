# go-eta Blueprint

## System Overview
Go module `github.com/i-ebraheem/go-eta`: a client for the Egyptian Tax Authority (ETA) that builds, submits and follows e-invoices and e-receipts, and signs e-invoices. Applications import it; it has no database, server or user interface of its own. It is pure Go (no cgo).

It has only been tested against fakes and official SDK samples, never against the real ETA. Keep saying so where a behaviour is unconfirmed; do not present it as settled.

```mermaid
flowchart LR
  app[Application] --> invoice & receipt
  app --> queue
  queue -->|Store interface| table[(Application's table)]
  queue -->|Transport interface| invoice & receipt
  queue --> eta
  invoice --> signer
  invoice --> cades --> signer --> key[PKCS#12 file or token]
  invoice & receipt --> taxcalc[internal/taxcalc]
  invoice & receipt --> eta[root package eta]
  codes & doctypes --> eta
  eta -->|HTTPS| ETA[ETA identity and API]
```

The root [README](./README.md) documents use by applications. Newcomers start with [docs/onboarding](./docs/onboarding/README.md).

## Local Interface & Invariants
Package `eta`, the core that the other packages share.

### Interface
- `New(Options) (*Client, error)`; `Client.Do`, `DoRaw`, `Token`, `WaitSearch`, `ClockSkew`, `Endpoints` [client.go:Client]
- `Environment` (`EnvPreprod`, `EnvProduction`), `Endpoints`, `POSCredentials`, `Exchange` [client.go:Options]
- `Amount` with `ParseAmount`, `MustAmount`, `AmountFromFloat`, `AmountFromInt` and its arithmetic methods [amount.go:Amount]
- `Serialize(doc)`: the canonical text that is hashed and signed [serialize.go:Serialize]
- `FieldError`, `FieldErrors` for problems in a document, found here or reported by ETA; `APIError` with `Kind` (`ErrorKind`) and `Temporary` for refused calls, including a token request not sent because credentials are missing [errors.go:FieldError, errors.go:APIError]
- `ErrAmount`; `ErrResponseTooLarge` past `MaxResponseBytes` (16 MiB) [amount.go:ErrAmount, client.go:MaxResponseBytes]

### Invariants
- Money is always `Amount`: 5 decimals in an `int64`, rounded half away from zero. Never calculate with floats. The one exception is `invoice.Summary.Total`, kept undecoded as `any` [amount.go:Amount, invoice/api.go:Summary]
- An invalid `Amount` stays invalid through arithmetic and refuses to be marshalled. Check `Valid` before trusting `Cmp`, `Sign` or `IsZero` [amount.go:Amount.Valid]
- `Serialize` keeps the document's order and the literal text of numbers, upper-cases names and drops the root `signatures` property. Any change alters every signature and receipt UUID [serialize.go:Serialize]
- A `Client` is safe for concurrent use. Reuse it, so its token stays cached [client.go:Client]
- The client secret, the pre-shared key and the token are removed from errors and from `Exchange`; an answer that was not read whole is dropped, since it could end in part of a secret [client.go:Client.redact, client.go:Client.apiError]
- Redirects are not followed unless the caller's HTTP client sets `CheckRedirect` [client.go:New]
- `RootCAs` is refused for production and with a custom HTTP transport [client.go:trusting]
- A request is repeated only once, after a 401 [client.go:Client.DoRaw]
- `Do` leaves `out` untouched on an empty 2xx body, so a read must check that it got something [client.go:Client.Do]
- Token request forms and the mapping of error codes are not confirmed against the real ETA [client.go:Client.requestToken, errors.go:APIError.Kind]

### Side Effects
- HTTPS calls to ETA's identity service and API; token, clock skew and pacing are kept in memory only [client.go:Client]
- Calls and searches are spaced using the real clock, not `Options.Now` [client.go:Client.throttle, client.go:Client.WaitSearch]
- `Options.Observe` receives each API attempt with its response body, which can hold personal and tax data; not the request body, and not token requests [client.go:Options, client.go:Exchange]

## Subdirectories & System Boundaries
- invoice: [invoice/CLAUDE.md](./invoice/CLAUDE.md) - e-invoices and credit and debit notes: build, sign, submit, read; queue transport
- receipt: [receipt/CLAUDE.md](./receipt/CLAUDE.md) - e-receipts: build, UUID chain, submit, read; queue transport
- queue: [queue/CLAUDE.md](./queue/CLAUDE.md) - sending and polling over the application's own table, with claims
- cades: [cades/CLAUDE.md](./cades/CLAUDE.md) - the CAdES-BES signature structure
- signer: [signer/CLAUDE.md](./signer/CLAUDE.md) - private keys: PKCS#12 files and Windows store tokens
- codes: [codes/CLAUDE.md](./codes/CLAUDE.md) - item code registration and search; [codes/lists](./codes/lists/CLAUDE.md) - embedded SDK code lists
- doctypes: [doctypes/CLAUDE.md](./doctypes/CLAUDE.md) - document types and workflow parameters
- taxrules: [taxrules/CLAUDE.md](./taxrules/CLAUDE.md) - dated VAT codings
- messages: [messages/CLAUDE.md](./messages/CLAUDE.md) - Arabic and English error texts
- etatest: [etatest/CLAUDE.md](./etatest/CLAUDE.md) - in-process fake of ETA for tests
- internal: [internal/CLAUDE.md](./internal/CLAUDE.md) - tax arithmetic shared by invoice and receipt
- cmd: [cmd/CLAUDE.md](./cmd/CLAUDE.md) - `eta-init`, which writes the code that makes ETA optional in an application

## Global Invariants
- Stored documents are sent byte for byte. Re-marshalling breaks the signature or the UUID [invoice/api.go:Submit, receipt/api.go:Batch]
- After an unclear send, look the document up before sending it again. Only a conclusive "not found" may lead to a resend. This needs a transport that implements `queue.Lookuper`, as both here do [queue/runner.go:pass.collect]
- Treat an unexpected answer from ETA as an error, never as "nothing there" [invoice/api.go:errNoList]
- After a PIN failure never try the same PIN again: a token locks after a few wrong ones. Each signer enforces this for itself; reopening one with the same PIN costs another try [signer/token.go:tokenSigner]
- The root, `queue` and `receipt` packages do not depend on `signer`, `cades`, or the PKCS#12, `golang.org/x/sys` and decimal libraries [deps_test.go:TestLightDependencies]
- Every `Code*` constant needs an Arabic and an English text in `messages` [messages/messages.go:own]
- README examples are checked against the real example code: change both together [readme_test.go]
- When code changes, update the package's `CLAUDE.md` and the guide in `docs/onboarding` in the same change.

## Global Side Effects
- Network: only ETA's identity and API hosts, through `eta.Client`. Issued documents have legal effect, so tests must use `etatest` or a local fake, never real endpoints.
- Storage: the packages have none. The application's table is reached through `queue.Store`. Only the `eta-init` command writes files.

## System Verification
- Run: `go test ./...`
- Also, as CI does: `gofmt -l .`, `go vet ./...`, `go test -race ./...`, `GOOS=windows go vet ./...`, and `CGO_ENABLED=0 go build ./...` for linux and windows

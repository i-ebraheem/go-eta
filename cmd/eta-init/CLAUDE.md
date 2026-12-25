# eta-init

## Overview
Generator that writes the seam making ETA support optional in an application: a neutral interface, a go-eta implementation behind `!noeta` and a disabled one behind `noeta`. It only writes files; it runs no command and changes no `go.mod`. [main.go:package doc]

`go run github.com/i-ebraheem/go-eta/cmd/eta-init -kind invoice|receipt|both -dir internal/taxauthority`

## Interface
- Flags `-kind` and `-dir`; no exported Go API. `run(args, wd, out)` is `main` with its inputs, used by tests. [main.go:run]
- Output, the package named after the last element of `-dir`, from the embedded `templates/*.tmpl` [main.go:files, render]:

| Generated file | Build | Contents |
| --- | --- | --- |
| `port.go` | both | `Service`, `Config`, `Deps`, `Report`, DTOs, `disabled`, `ErrDisabled` |
| `eta_on.go` | `!noeta` | `Available = true`, `New`, runners, signing, receipt mapping |
| `store_on.go` | `!noeta` | `store` (a `queue.Store`) stubs for the application to fill in |
| `eta_off.go` | `noeta` | `Available = false`, `New` returning `disabled` |

Template data is `Package`, `Invoice`, `Receipt`. [main.go:data]

## Invariants

### Generator
- Nothing is overwritten: an existing target file, or a `.go` file of another package in `-dir`, is refused. [main.go:checkExisting, create]
- All files are rendered (and `gofmt`-formatted) before any is written; a failed write removes the files this run wrote, but not a directory it created. [main.go:run, create]
- `-dir` must resolve, symlinks included, to a directory below the module root of the working directory, not in a nested module, `testdata`, `vendor` or a `.`/`_` directory, and give an importable package name. [main.go:resolve]
- A new template must be added to `files`. [main.go:files]

### Generated code (the templates)
- `port.go` is built in both builds: it must not import go-eta, and neither may `eta_off.go`. A `noeta` build links no go-eta package. [templates/port.go.tmpl, templates/eta_off.go.tmpl; confirmed by main_test.go:TestGeneratedCode]
- Both builds expose the same `Available` and `New(Config, Deps)`. [templates/eta_on.go.tmpl, templates/eta_off.go.tmpl]
- When `Config.Enabled` is false, `New` returns `disabled`, which makes no calls. `IssueReceipt` returns `ErrDisabled`; `Run*` return an empty report and no error. Empty `Environment` means preprod. [templates/eta_on.go.tmpl:New, templates/port.go.tmpl:disabled]
- The invoice runner sets `RebuildUnsent`; the receipt runner sets `Ordered`. See [queue](../../queue/CLAUDE.md). [templates/eta_on.go.tmpl:New]
- `prepareInvoice` returns issuer settings, signer opening and every `invoice.Sign` error as `queue.Hold`; bad client settings are an error from `New`. After `signer.ErrPIN` or `ErrPINBlocked` the service never reopens the signer; other signer errors close it for a later retry. [templates/eta_on.go.tmpl:prepareInvoice, hold]
- A receipt-only package imports neither `signer` nor `cades`. [templates/eta_on.go.tmpl; main_test.go:TestGeneratedCode]
- Migrations and ETA columns belong outside the build tag; the application inserts rows in its own transactions. [templates/port.go.tmpl, templates/store_on.go.tmpl]

## Side Effects
- Creates `-dir` if needed and writes four files (mode 0644); prints next steps. [main.go:run]

## Editing notes
- Templates are Go `text/template`; literal `{{` in generated Go needs care (see the spaced `[]receipt.Tax{ {...} }`).
- `testdata/pin_store.go.txt` replaces the stubbed store inside a generated package and `pin_test.go.txt` adds tests of its signer behaviour; keep them in step with the templates. [main_test.go:pinTest]
- When templates change the generated API, check the root README's eta-init section.

## Verification
- Run: `go test ./cmd/eta-init/...` (builds and vets generated modules for linux and windows, with and without `noeta`, and tests them on the host; `-short` skips that).

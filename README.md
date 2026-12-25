# go-eta

Go building blocks for the Egyptian Tax Authority (ETA): **e-invoices** (B2B and export invoices, credit and debit notes, version 1.0) and **e-receipts** (B2C, version 1.2).

> **Status:** tested against in-process fakes and samples from the ETA SDK only. Nothing has been run against ETA pre-production or production. Read [What is unconfirmed](#what-is-unconfirmed) before relying on it.

It covers building and validating documents, canonical serialization, CAdES-BES signing of invoices (`.pfx` file, or the Windows certificate store and USB tokens), receipt UUIDs and QR text, submission and status calls, EGS code management, a submit-and-poll queue over your own tables, and a fake ETA for your tests.

It owns no tables, opens no transactions, reads no settings, logs nothing and runs no background work of its own. CGO is not needed.

**New to the code?** [The newcomer guide](docs/onboarding/README.md) walks through this repository line by line. It is a single page, `docs/onboarding/go-eta-guide.html`: clone the repository or download the file and open it in a browser, because GitHub shows HTML as source.

```
go get github.com/i-ebraheem/go-eta
```

| Package | Contents |
|---|---|
| `go-eta` (`eta`) | Environments, `Amount`, `Serialize`, the authenticated `Client`, `APIError`, `FieldErrors` |
| `go-eta/invoice` | Invoice types, `Build`, `Sign`, API calls, queue `Transport` |
| `go-eta/receipt` | Receipt types, `Build`, `UUID`, `QR`, `Quirks`, API calls, queue `Transport` |
| `go-eta/queue` | Submit and poll runner over rows the application stores |
| `go-eta/signer` | PKCS#12 signer (any OS) and Windows certificate store signer |
| `go-eta/cades` | CAdES-BES `Sign` and `Verify` |
| `go-eta/codes` | Register, reuse and search EGS and GS1 codes |
| `go-eta/codes/lists` | The SDK's static code lists (tax types, units, countries and so on) |
| `go-eta/doctypes` | ETA's document types, their JSON schemas and time limits |
| `go-eta/taxrules` | Dated VAT codings the application picks by class of supply |
| `go-eta/messages` | Arabic and English text for error codes and ITIDA signature codes |
| `go-eta/etatest` | Fake ETA server for tests |
| `go-eta/cmd/eta-init` | Writes an optional-ETA seam into an application |

An application that imports only `receipt` and `queue` links no signing or PKCS#12 code.

## Quick start: an invoice

<!-- from: invoice/example_test.go -->
```go
ctx := context.Background()
client, err := eta.New(eta.Options{Environment: eta.EnvPreprod,
	ClientID: os.Getenv("ETA_CLIENT_ID"), ClientSecret: os.Getenv("ETA_CLIENT_SECRET")})
if err != nil {
	log.Fatal(err)
}

address := invoice.PartyAddress{BranchID: "0", Country: "EG", Governate: "Cairo",
	RegionCity: "Nasr City", Street: "Street", BuildingNumber: "1"}
doc, err := invoice.Build(invoice.Input{
	Type: invoice.TypeInvoice, IssuedAt: time.Now().Add(-time.Minute),
	ActivityCode: "4620", InternalID: "INV-1",
	Issuer:   invoice.Party{Type: "B", ID: "113317713", Name: "Issuer Co", Address: address},
	Receiver: invoice.Party{Type: "B", ID: "200300400", Name: "Receiver Co", Address: address},
	Lines: []invoice.LineInput{{
		Description: "Steel sheet", ItemType: "EGS", ItemCode: "EG-113317713-SH1", UnitType: "KGM",
		Quantity: eta.MustAmount("10"), UnitPrice: eta.MustAmount("45.50"),
		Taxes: []invoice.TaxInput{{Type: "T1", SubType: "V009", Rate: eta.MustAmount("14")}},
	}},
})
if err != nil {
	log.Fatal(err) // eta.FieldErrors: every problem at once
}

seal, err := signer.OpenPKCS12File("seal.pfx", os.Getenv("ETA_PFX_PASSWORD"))
if err != nil {
	log.Fatal(err)
}
defer seal.Close()
signed, err := invoice.Sign(ctx, seal, doc, time.Now())
if err != nil {
	log.Fatal(err)
}
// signed.Body is what to store and send, byte for byte.
result, err := invoice.Submit(ctx, client, [][]byte{signed.Body})
if err != nil {
	log.Fatal(err)
}
fmt.Println(result.SubmissionUUID, len(result.RejectedDocuments))
```

`Build` computes the taxes. T1, T2 and T4 come from their rates; T3 and the fees T5 to T20 take a declared `Fixed` amount. A line needs a tax, or `NoTax` for an issuer not registered for VAT. Values your books have already rounded can be passed as `LineInput.Net` and `TaxInput.Amount`. A line discount is a `DiscountRate`, or a `DiscountAmount` when a rate cannot express it. `Input.ExtraDiscount` comes off after tax and reduces none: spread a discount that should reduce tax over the lines as `DiscountAmount`. Check the issuer settings once with `invoice.ValidateIssuer`.

A person (receiver type P) needs an ID and a name from `invoice.PersonIDThresholdEGP` (25,000 EGP) up; `Input.PersonIDThreshold` changes the figure and `Input.NoPersonIDCheck` turns the check off.

**Exports** are types `ei`, `ec` and `ed` (`invoice.TypeExportInvoice` and so on): a receiver of type F outside EG with an ID, name and address, `WeightUnitType` and `WeightQuantity` on every line, and a `ServiceDeliveryDate`. `Payment`, `Delivery` and `ServiceDeliveryDate` are optional on domestic documents.

### Signing

A signature embeds the signer's certificate only. It names its algorithm rsaEncryption, as ETA's signed sample does; `invoice.Sign(..., cades.WithSHA256WithRSA())` names it sha256WithRSAEncryption, as ITIDA's format document does.

**Tokens lock after a few wrong PINs.** The Windows store signer reports `signer.ErrPIN`, `ErrPINBlocked`, `ErrNoToken` and `ErrCancelled`. With a PIN supplied, any failure that is not clearly a missing token or a cancellation counts as `ErrPIN`, and after `ErrPIN` or `ErrPINBlocked` that signer never uses the key again. Do not open another with the same PIN: keep the PIN in memory only, and clear a stored one after `ErrPIN`, or each restart costs one try.

## Quick start: a receipt

Receipts are not signed. Their identity is the `uuid`, computed from their content, so they are built at the time of sale and stored.

<!-- from: receipt/example_test.go -->
```go
ctx := context.Background()
client, err := eta.New(eta.Options{Environment: eta.EnvPreprod,
	ClientID: os.Getenv("ETA_CLIENT_ID"), ClientSecret: os.Getenv("ETA_CLIENT_SECRET"),
	POS: &eta.POSCredentials{Serial: "POS1", OSVersion: "os"}})
if err != nil {
	log.Fatal(err)
}

issued := time.Now()
built, err := receipt.Build(receipt.Input{
	Kind: receipt.Sale, Number: "R-1", IssuedAt: issued,
	PreviousUUID: "", // this point of sale's previous receipt
	Seller: receipt.Seller{RIN: "113317713", CompanyTradeName: "Shop", BranchCode: "0",
		DeviceSerialNumber: "POS1", ActivityCode: "4772",
		BranchAddress: receipt.Address{Country: "EG", Governate: "Cairo", RegionCity: "Nasr City",
			Street: "Street", BuildingNumber: "1"}},
	Lines: []receipt.Line{{
		InternalCode: "P1", Description: "Item", ItemType: "EGS", ItemCode: "EG-113317713-P1", UnitType: "EA",
		Quantity: eta.MustAmount("3"), UnitPrice: eta.MustAmount("11.40"), TaxInclusive: true,
		Taxes: []receipt.Tax{{Type: "T1", SubType: "V009", Rate: eta.MustAmount("14")}},
	}},
})
if err != nil {
	log.Fatal(err) // eta.FieldErrors
}
// Store built.Body and built.UUID with the sale, then print the receipt.
fmt.Println(receipt.QR(client.Endpoints().Portal, built.UUID, issued, built.Total, "113317713", receipt.Quirks{}))

result, err := receipt.Submit(ctx, client, [][]byte{built.Body}, receipt.Quirks{})
if err != nil {
	log.Fatal(err)
}
fmt.Println(result.SubmissionUUID, len(result.RejectedDocuments))
```

Each receipt names the previous one of the same point of sale (`PreviousUUID`), so read and store it in one transaction.

For an insured sale set `Input.Contractor` to the contractor's name and amount: the beneficiary's amount is the total less it, and the payment method defaults to `CC`. Never put a patient, doctor or diagnosis in any field. A person needs an ID and a name from `Input.BuyerIDThreshold` up, 25,000 EGP by default. ETA's notice of August 2024 names 25,000 EGP and the receipt v1.2 SDK page says 150,000; it is unconfirmed whether the notice covers receipts, and the default is the stricter figure. Set the threshold to 150,000 to follow the SDK page; `NoBuyerIDCheck` turns the check off. ETA's FAQ says `posmodelframework` and `presharedkey` are not mandatory, so leave them out of `POSCredentials`.

`receipt.Batch` is the submission JSON for uploading in ETA's portal by hand. `receipt.SubmitDeadline` and `receipt.CorrectionDeadline` give the latest times.

## Client options

| Option or call | Use |
|---|---|
| `Options.Language` | `en` (default) or `ar`, sent as `Accept-Language` |
| `Options.RootCAs` | Trust the test root of ETA's pre-production environment; refused for production |
| `Options.Observe` | Sees method, path, status, `correlationId`, duration and response body of each API request, never the token request, headers or credentials. Bodies hold personal data. |
| `APIError.CorrelationID` | Quote it to ETA about a failed call |
| `Client.ClockSkew` | How far ETA's clock is ahead of yours, once an answer has arrived |

## Tax rules and messages

`taxrules.Default().At(taxrules.SoapAndDetergents, soldAt)` returns the tax type, subtype and rate for that day in Cairo. Soap and detergents before 29 July 2026, and supply-and-install contracting before 18 July 2025, have no built-in rule: add yours with `Table.With`. `messages.Arabic` and `messages.English` turn an `eta.FieldError` into text for a user.

## The queue

Submitting directly loses track of documents when an answer is lost. `queue.Runner` records each attempt before sending, looks a document up before sending it again, and resends the stored bytes unchanged. You call `RunOnce` on your own schedule.

```
pending -> submitted -> valid | invalid | rejected | cancelled
```

- **Receipts:** set `Ordered: true`, store the built body with the row, and use `receipt.Transport`.
- **Invoices:** use `invoice.Transport`. You may store the row without a body and give the runner a `Prepare` function that builds and signs it. Return `eta.FieldErrors` only for problems of that document, or every row turns invalid. Wrap problems of every row (settings, the signer, an expired certificate) in `queue.Hold`: the runner puts that row off, prepares no other in that pass and still sends the rows that have a body. A plain error is retried for every row, which a token with a wrong PIN does not survive. `Prepare` runs only while a row has no stored body, so nothing has been sent for it; the issue time must not be in the future. When you reset a refused row to rebuild it, use a new issue time, so that a lookup can tell the two apart. With `RebuildUnsent`, see [Resend or rebuild](#resend-or-rebuild).

**Never re-marshal a stored body.** The bytes hashed are the bytes stored are the bytes sent.

### Writing a Store

You implement three methods over your own table, and two more if [several processes](#several-processes) share it. You insert the rows yourself, in the transaction that records the sale or invoice.

| Method | Return or write |
|---|---|
| `Due` | Pending rows, oldest first. Ordered mode: include rows not yet due, in chain order. Otherwise leave them out. |
| `ToPoll` | Submitted rows, plus valid or cancelled ones you still watch. Leave out rows not yet due and order the rest by their last `Save`, oldest first: a failed status check is saved without `Checked`, so ordering by the last check lets failing rows fill the limit for good. Keep watching a row whose cancellation or rejection is `requested`. |
| `Save` | Always `Status`, `Attempts`, `NextAttempt`, `Errors`. `Body`, `UUID`, `LongID`, `SubmissionUUID` only when non-empty; `Cancellation` and `Rejection` only when `Checked`. It must be durable on return. |

`Body` must come back byte for byte: use a blob, not a JSON column that reformats it. One `Runner` keeps its own passes apart; without a `queue.Claimer` nothing stops a second runner or process over the same rows, so run only one.

**With an ORM (such as GORM):** update named columns or a map in `Save`, because struct updates often skip zero values (`Attempts` 0, a zero `NextAttempt`, no errors). Do not call `RunOnce` inside a transaction.

**With `database/sql` on a single connection** (usual with SQLite): close each `Rows` before returning and leave no transaction open between calls. The runner never calls the store while an HTTP request is in flight.

<!-- from: queue/example_test.go -->
```go
// sqlStore is a queue.Store and queue.Claimer over one table with database/sql,
// so several processes may work on it. It works with a pool of one connection:
// every method finishes its statement before returning.
//
//	CREATE TABLE eta_rows (
//	  id TEXT PRIMARY KEY, seq INTEGER NOT NULL, status TEXT NOT NULL,
//	  body BLOB, attempts INTEGER NOT NULL, next_attempt INTEGER NOT NULL,
//	  uuid TEXT NOT NULL, long_id TEXT NOT NULL, submission_uuid TEXT NOT NULL,
//	  errors TEXT NOT NULL, checked_at INTEGER NOT NULL,
//	  saved_at INTEGER NOT NULL DEFAULT 0,
//	  cancel_phase TEXT NOT NULL, reject_phase TEXT NOT NULL,
//	  claim_owner TEXT NOT NULL, claim_until INTEGER NOT NULL)
type sqlStore struct{ db *sql.DB }

const columns = `id, status, body, attempts, next_attempt, uuid, long_id, submission_uuid`

func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func (s sqlStore) rows(ctx context.Context, query string, args ...any) ([]queue.Item, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []queue.Item
	for rows.Next() {
		var it queue.Item
		var next int64
		if err := rows.Scan(&it.ID, &it.Status, &it.Body, &it.Attempts, &next, &it.UUID, &it.LongID, &it.SubmissionUUID); err != nil {
			return nil, err
		}
		if next != 0 {
			it.NextAttempt = time.UnixMilli(next)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// Due is for receipts (queue.Runner.Ordered): rows not yet due and rows claimed
// by others are included, in chain order. For invoices add
// "AND next_attempt <= ?".
func (s sqlStore) Due(ctx context.Context, limit int) ([]queue.Item, error) {
	return s.rows(ctx, `SELECT `+columns+` FROM eta_rows WHERE status = 'pending' ORDER BY seq LIMIT ?`, limit)
}

// ToPoll also watches valid rows for three days, in case ETA rejects them, and
// for as long as a cancellation or rejection is open. Rows not yet due are left
// out and the rest take turns by saved_at, which a failed check renews too:
// checked_at alone would keep failing rows ahead of all others.
func (s sqlStore) ToPoll(ctx context.Context, limit int) ([]queue.Item, error) {
	now := time.Now()
	since := millis(now.Add(-72 * time.Hour))
	return s.rows(ctx, `SELECT `+columns+` FROM eta_rows
		WHERE next_attempt <= ? AND (status = 'submitted' OR (status = 'valid'
			AND (checked_at > ? OR cancel_phase = 'requested' OR reject_phase = 'requested')))
		ORDER BY saved_at LIMIT ?`, millis(now), since, limit)
}

// Claim takes a pending row that no one else holds. The UPDATE is what makes it
// atomic. Every process must use the same clock.
func (s sqlStore) Claim(ctx context.Context, id, owner string, until time.Time) (queue.Item, bool, error) {
	_, err := s.db.ExecContext(ctx, `UPDATE eta_rows SET claim_owner = ?, claim_until = ?
		WHERE id = ? AND status = 'pending' AND (claim_owner IN ('', ?) OR claim_until <= ?)`,
		owner, millis(until), id, owner, millis(time.Now()))
	if err != nil {
		return queue.Item{}, false, err
	}
	rows, err := s.rows(ctx, `SELECT `+columns+` FROM eta_rows
		WHERE id = ? AND status = 'pending' AND claim_owner = ?`, id, owner)
	if err != nil || len(rows) == 0 {
		return queue.Item{}, false, err
	}
	return rows[0], true, nil
}

func (s sqlStore) Release(ctx context.Context, id, owner string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE eta_rows SET claim_owner = '', claim_until = 0
		WHERE id = ? AND claim_owner = ?`, id, owner)
	return err
}

// Save writes a claimed row only while the claim is still the Update's Owner.
// Without an Owner it comes from polling and leaves pending rows alone.
func (s sqlStore) Save(ctx context.Context, id string, u queue.Update) error {
	problems, err := json.Marshal(u.Errors)
	if err != nil {
		return err
	}
	var body, checked, cancel, reject any // NULL keeps the stored value
	if len(u.Body) > 0 {
		body = u.Body
	}
	if u.Checked {
		checked = millis(u.At)
		cancel, reject = string(u.Cancellation.Phase), string(u.Rejection.Phase)
	}
	owner := u.Owner
	if u.ClaimUntil.IsZero() {
		owner = "" // the claim ends with this write
	}
	result, err := s.db.ExecContext(ctx, `UPDATE eta_rows SET status = ?, attempts = ?, next_attempt = ?, errors = ?,
		body = COALESCE(?, body), checked_at = COALESCE(?, checked_at),
		uuid = COALESCE(NULLIF(?, ''), uuid), long_id = COALESCE(NULLIF(?, ''), long_id),
		submission_uuid = COALESCE(NULLIF(?, ''), submission_uuid),
		cancel_phase = COALESCE(?, cancel_phase), reject_phase = COALESCE(?, reject_phase),
		claim_owner = ?, claim_until = ?, saved_at = ?
		WHERE id = ? AND (claim_owner = ? AND ? <> '' OR ? = '' AND status <> 'pending')`,
		string(u.Status), u.Attempts, millis(u.NextAttempt), string(problems),
		body, checked, u.UUID, u.LongID, u.SubmissionUUID, cancel, reject,
		owner, millis(u.ClaimUntil), millis(u.At), id, u.Owner, u.Owner, u.Owner)
	if err != nil || u.Owner == "" {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		err = queue.ErrClaimLost
	}
	return err
}
```

### Several processes

A store that also implements `queue.Claimer` can be shared. The runner claims each row just before it looks it up, prepares it or sends it, and works on the row as `Claim` returns it.

- `Claim` atomically takes a `Pending` row that no other owner holds a live claim on. `Release` gives the claim back and changes nothing else.
- A `Save` with an `Owner` writes only if the row's claim is still that owner's, and returns `queue.ErrClaimLost` otherwise, also when the claim was released since. A non-zero `ClaimUntil` keeps the claim; zero releases it. A `Save` without an `Owner` comes from polling, which takes no claim.
- In `Ordered` mode `Due` must still return the rows others have claimed. A runner stops at a row it does not get, so nothing overtakes.
- A claim lasts `Runner.ClaimFor`, 10 minutes by default, and is renewed just before sending. Keep it well above your HTTP timeout: a row whose claim ran out during a request may be sent by another process before ETA can report the first send. Compute and compare claim times on one clock.

A pass that made a request and could not save a row's outcome (a cancelled context, a store failure) leaves that row's claim to run out, so that nothing looks it up before ETA can have indexed the send. A crashed process leaves its claims to run out. The next holder of a row that may have been sent (`Attempts` above zero) looks it up first.

**Dequeuing.** Delete or locally cancel a row, in one transaction, only if it is `Pending`, unclaimed and `Attempts` is zero; otherwise ETA may hold the document. Without a `Claimer` there is nothing to show that a running pass has the row, so also make sure none is running.

### One document now

`Runner.Submit(ctx, item)` sends just the given rows, whatever their `NextAttempt`. It needs a `Claimer` store, so that an item loaded a moment ago is not sent again, and it is refused on `Ordered` runners. `Runner.Refresh(ctx, item)` asks ETA about just the given rows, whatever their `NextAttempt` and `PollLimit`; pass them as just loaded. Both return `queue.ErrBusy` while the same runner is in a pass.

### Resend or rebuild

A stored body is resent as it is. With `Runner.RebuildUnsent`, a row whose `Attempts` is zero is instead given to `Prepare` again, so it gets a new issue time and the current settings. That is a row never sent, or one ETA clearly refused to take (bad request, access refused, 429). Once a send may have arrived the bytes never change. After a `Hold`, the other rows are sent as stored. It needs `Prepare`, is refused on `Ordered` runners, and assumes that every send of these rows goes through the runner: do not turn it on if you also upload stored bodies by hand.

### Cancellation and rejection

The issuer may cancel a valid invoice and the receiver may reject it, and the other party has a window to decline. `invoice.Transport` reports where each request is in `Update.Cancellation` and `Update.Rejection`, decided from the dates ETA gives:

| `Phase` | Meaning | `Status` |
|---|---|---|
| empty | No request | `valid` |
| `requested` | Open; `FinalAt` says when it takes effect, if known | `valid` |
| `declined` | The other party declined | `valid` |
| `final` | It took effect | `cancelled` or `rejected` |

`Status` is `cancelled` or `rejected` only when final: ETA says so, there is no standing decline, and any window it names has passed by ETA's clock. Anything unreadable counts as still open. A `submitted` or `invalid` document keeps that status. Receipts report no phases.

## Making ETA optional in an application

There are three independent switches.

1. **At project creation:** run `eta-init` inside your module to write the seam, or do not have it at all.
   ```
   go run github.com/i-ebraheem/go-eta/cmd/eta-init -kind invoice|receipt|both -dir internal/taxauthority
   ```
2. **At build time:** `-tags noeta` leaves ETA, and every go-eta package, out of the binary.
3. **At run time:** `Config.Enabled`, per customer, off by default. When off, nothing is sent.

`eta-init` writes `port.go` (your app's neutral interface), `eta_on.go`, `store_on.go` (a `queue.Store` for you to fill in) and `eta_off.go`. It overwrites nothing and runs no command. Keep database migrations and ETA columns **outside** the build tag, so one database can move between builds. `Available` tells your UI whether this build has ETA at all.

## What is unconfirmed

Only ETA pre-production can settle these. For receipts, `receipt.Quirks` flips the following without a new release; the zero value is our default.

| Point | Default | Quirk |
|---|---|---|
| Receipt type casing | `s`, `r`, `RWR` (specification table; samples use capitals) | `UpperCaseReceiptType` |
| Return type code | `r` | `ReturnType`, for example `SR` |
| UUID letter case | lower-case hex | `UpperCaseUUID` |
| Empty `uuid` field while hashing | included | `OmitEmptyUUIDFromHash` |
| Exempt line | sends a zero-amount T1 item | `OmitExemptTaxItem` |
| `signatures` in the submission | sent as an empty list | `OmitSignatures` |
| Seconds in the QR link's time | left out, as in the SDK's example | `QRKeepSeconds` |
| Quotes, backslashes, control characters | replaced by spaces | `KeepSpecialCharacters` |

Also unconfirmed, with no switch:

- **The receipt UUID algorithm as a whole.** The UUID of the SDK's sample receipt could not be reproduced.
- Token requests, including the point-of-sale headers.
- How the document search matches, how soon it indexes, and how it ends a result. A lost invoice submission is resolved through it: an answer that is not clearly complete defers the row instead of resending.
- Response shapes of the receipt, code and document type endpoints.
- What an invoice's `status` says while a cancellation or rejection can still be declined, and the format of its request dates. The SDK contradicts itself on the first, so the dates decide.
- Tax bases: invoices include T3 in the T2 base (as the SDK's sample invoice does), receipts do not (as its calculation page says). T4 is taken on the net less item discounts, from the samples.

## Moving from decimal or float money

Amounts are `eta.Amount`: fixed point with 5 decimals, rounding half away from zero, range about ±92 trillion.

- From a decimal library: `eta.ParseAmount(d.String())`.
- From `float64`: `eta.AmountFromFloat(f)`, which fails on NaN, infinity or overflow. Convert stored values once, at the boundary, and do the arithmetic in `Amount`.
- Arithmetic returns no error. An overflow or division by zero gives an invalid value that stays invalid; check `Valid()`. The builders reject it.
- Totals computed by your float code can differ from `Build`'s in the fifth decimal. Compare before switching.

## Limitations

- The SDK does not say whether contractor and beneficiary rates are percentages or fractions: none is computed. Receipt `feesAmount` and `adjustment` are always zero, as the specification reserves them.
- A fee (T5 to T20) given only as a rate is refused: the SDK states no formula.
- The 25,000 EGP person threshold is from ETA's news of August 2024, not from the SDK pages. For receipts the v1.2 page says 150,000, and it is unconfirmed whether the news covers them.
- Export documents do not take `purchaseOrderDescription`, `salesOrderDescription` or `proformaInvoiceNumber`, and the rules of export notes against their invoices are left to ETA.
- Time windows (24 hours to submit a receipt, corrections, returns) are constants for you to enforce.
- If the search index lags more than 10 minutes behind a lost submission and ETA then refuses the resent document as already received, the row ends up invalid although ETA has the document.
- A lookup cannot tell a rebuilt invoice from the refused one if the internal ID, issuer and issue time are all the same. Use a new issue time when rebuilding.
- The Windows certificate store signer is compile-checked only.
- Code management calls do not enforce ETA's rate limits.

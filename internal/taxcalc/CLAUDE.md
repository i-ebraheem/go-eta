# internal/taxcalc

## Overview
Computes the taxes and total of one line, shared by [invoice](../../invoice/CLAUDE.md) and [receipt](../../receipt/CLAUDE.md). Pure arithmetic on `eta.Amount`; inputs are already in EGP [taxcalc.go:Tax].

## Interface
- `Compute(path, line, report) Result`: `Result{Amounts, Fees, Total}`; `Amounts` is parallel to `Line.Taxes`; problems go to `report` under `path` [taxcalc.go:Compute]
- `Booked(booked, computed, foreign, report)`: returns the booked value, reporting one that differs too much; a booked value that is negative, invalid or on a foreign line is reported and the computed one returned; also used for invoice line nets [taxcalc.go:Booked]
- `Line{Net, ValueDifference, ItemsDiscount, Taxes, T2IncludesT3, Foreign}`, `Tax{Type, SubType, Rate, Fixed, Booked}` [taxcalc.go:Line]
- `Code*` constants, which the callers re-export (`receipt` leaves out `CodeBookedMismatch`, as it books nothing) [taxcalc.go:CodeRequired]

## Invariants
Bases, in computation order [taxcalc.go:Compute]:

| Step | Taxes | Amount |
|---|---|---|
| 1 | T3, T5 to T20 | declared `Fixed`; on EGP lines a `Booked` value wins |
| 2 | `Fees` | sum of T5 to T12 |
| 3 | T2 | rate of (`Net` + `Fees` + `ValueDifference`, plus T3 if `T2IncludesT3`) |
| 4 | T1 | rate of (`Net` + `Fees` + `ValueDifference` + T3 + T2) |
| 5 | T4 | rate of (`Net` - `ItemsDiscount`) |

- `Total` = `Net` + T1 + T2 + T3 + `Fees` + T13..T20 - T4 - `ItemsDiscount`. `ValueDifference` affects only the T1 and T2 bases; T13 to T20 enter the total but no base [taxcalc.go:Compute]
- `T2IncludesT3` follows the official invoice sample (invoices set it); receipts leave it off [taxcalc.go:Line]
- T1, T2, T4 refuse a `Fixed`; T3 refuses a rate; any of T5 to T20 with a rate but no amount is `unsupported`, since ETA states no formula [taxcalc.go:Compute]
- Types are `T1` to `T20`, once per line, each with a subtype; rates are 0 to 999; no tax or line total may be negative [taxcalc.go:number, taxcalc.go:Compute]
- A booked value may differ from the computed one by at most 0.01 and is refused on foreign-currency lines [taxcalc.go:Booked]
- Overflow is not reported: the result is an invalid `Amount`, so callers check `Valid` [taxcalc.go:Compute]

## Side Effects
- None beyond calling `report`.

## Verification
- Run: `go test ./internal/taxcalc/...`
- A change here affects both callers: also run `go test ./invoice/... ./receipt/...`

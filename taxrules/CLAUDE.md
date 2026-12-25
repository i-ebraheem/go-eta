# taxrules

## Overview
Dated VAT codings: the tax type, subtype and rate a class of goods or services takes on a given day in Egypt. The application decides which class an item belongs to. Only codings that are certain are built in; it is not a full account of Egyptian VAT and is not tax advice. All code is in `taxrules.go`; errors use the [root package](../CLAUDE.md)'s `FieldError`.

## Interface
- `Default()`: the built-in `*Table` [taxrules.go:Default].
- `New(rules)`: a checked table, or every problem as `eta.FieldErrors` [taxrules.go:New].
- `Table.With(rules...)`: a new table with rules added; one with the same class and `From` replaces the existing rule, which is how to correct or end a built-in one [taxrules.go:Table.With].
- `Table.At(class, at)`: the `Rule` for the Cairo day at that instant, normally the time of sale [taxrules.go:Table.At].
- `Table.Rules()`: a copy of the rules [taxrules.go:Table.Rules].
- `Rule`, `Class` (`Standard`, `Exempt`, `Export`, `FreeZone`, `SoapAndDetergents`, `SupplyInstallContracting`; applications may add their own) [taxrules.go:Class, taxrules.go:Rule].
- `Date`, `DateOf(t)`, `Date.IsZero`, `Date.String` [taxrules.go:Date].
- `CodeNoRule`, `CodeRequired`, `CodeInvalid`, `CodeOutOfRange`, `CodeOverlap` [taxrules.go:CodeNoRule].

## Invariants
- At most one rule covers a class on any day. `From` and `To` are both inclusive; a zero `Date` means no limit [taxrules.go:Table, taxrules.go:Rule.covers].
- A `Table` never changes once made and is safe for concurrent use [taxrules.go:Table].
- `New` requires class, type and subtype, a rate from 0 to 100 (an unset `Rate` is 0%), real dates, `To` not before `From`, and no overlap [taxrules.go:New].
- No rule means an `eta.FieldError` (field `taxClass`, code `no_tax_rule`), never a guessed rate [taxrules.go:Table.At].
- Days are Cairo days, not the day in the zone of the given `time.Time` [taxrules.go:DateOf].
- The package must work without a time zone database. A missing or outdated one (without summer time from 2023) falls back to `cairoOffset`, correct from 2015. A change in Egypt's clock rules must update both `cairo` and `cairoOffset` [taxrules.go:cairo, taxrules.go:cairoOffset].
- Every built-in rule has a `Source`. `Default` builds its table without `New`; a test runs its rules through `New` [taxrules.go:Default].
- `SoapAndDetergents` (from 2026-07-29) and `SupplyInstallContracting` (from 2025-07-18) have no earlier rule on purpose: how their 5% table tax was coded is not settled, so the application supplies it with `With` [taxrules.go:Default].

## Side Effects
- `DateOf` and `At` load the `Africa/Cairo` zone from the system on each call, when there is one [taxrules.go:cairo].
- No network or package state.

## Verification
- Run: `go test ./taxrules/...`
- Tests import `time/tzdata`; non-test code must not depend on it.

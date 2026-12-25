# codes/lists

## Overview
The ETA SDK's static code lists, embedded in the binary: tax types and subtypes, units of measure, countries, taxpayer activities and currencies. All code is in `lists.go`; the parent is [codes](../CLAUDE.md). The lists are a snapshot: ETA may accept codes added later or refuse some listed here, and none of this is confirmed against the real ETA.

## Data
- `data/*.json`: the seven SDK files, stored byte for byte as downloaded.
- `data/SOURCE`: download date, and the SHA-256 and URL of each file.
- `data/.gitattributes`: turns off line ending conversion for the JSON.

Never edit or reformat a JSON file by hand. To refresh: download again, replace the files unmodified, update `data/SOURCE`, then update the counts and known duplicates in `lists_test.go` and the oddities listed in the package comment. Tests check the hashes against `SOURCE`.

## Interface
| List all | Find by code | Data file |
| --- | --- | --- |
| `TaxTypes` | `TaxType` | `TaxTypes.json` (T1 to T12) |
| `NonTaxableTaxTypes` | `NonTaxableTaxType` | `NonTaxableTaxTypes.json` (T13 to T20) |
| `TaxSubtypes` | `FindTaxSubtype` | `TaxSubtypes.json` |
| `UnitTypes` | `UnitType` | `UnitTypes.json` |
| `Countries` | `Country` | `CountryCodes.json` |
| `ActivityCodes` | `ActivityCode` | `ActivityCodes.json` |
| `Currencies` | `Currency` | `CurrencyCodes.json` |

- Find functions return `(value, bool)` [lists.go:TaxType, lists.go:FindTaxSubtype].
- `SubtypesOf(taxType)`: the subtypes of a tax type, nil for an unknown one [lists.go:SubtypesOf].
- `Entry` (`Code`, `NameEn`, `NameAr`); `TaxSubtype` adds `TaxType` [lists.go:Entry, lists.go:TaxSubtype].

## Invariants
- Lookups are exact, case included [lists.go:table.find].
- Every function returns copies; callers cannot change the cached tables [lists.go:table.list, lists.go:SubtypesOf].
- A duplicated code resolves to its first occurrence, and the full list keeps both [lists.go:load].
- One `record` type decodes all files because `encoding/json` ignores key case (`code`/`Code`) [lists.go:record].
- Upstream oddities are kept, not corrected [lists.go (package comment)]:
  - `ST` appears twice in units (a short ton, then "Sheet").
  - `KG` is a keg; a kilogram is `KGM`.
  - Most units have no Arabic name (`NameAr` is empty), and no currency has one.
  - `T9` and `T17` have the English name "Table tax (percentage)" but the Arabic names and subtypes of service charges.
  - Some names have spelling mistakes or trailing spaces.

## Side Effects
- None outside memory. Each file is decoded once, on first use, and cached; a decode failure panics, since embedded data that fails is a broken build [lists.go:load].

## Verification
- Run: `go test ./codes/lists/...`

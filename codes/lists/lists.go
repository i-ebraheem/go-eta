// Package lists embeds the static code lists of the ETA SDK: tax types and
// subtypes, units, countries, activities and currencies. data/SOURCE says where
// and when they were downloaded. They are a snapshot: ETA may accept codes
// added later, or refuse some listed here. None of this is confirmed against
// the real ETA.
//
// The files are stored unmodified, so upstream oddities show through:
//   - UnitTypes lists "ST" twice (a short ton, then "Sheet"); UnitType returns
//     the first and UnitTypes both.
//   - Most units have no Arabic name, and no currency has one.
//   - "KG" is a keg; a kilogram is "KGM".
//   - T9 and T17 are named "Table tax (percentage)" in English, while their
//     Arabic names and subtypes are those of service charges.
//   - Some names have spelling mistakes or trailing spaces.
//
// Lookups match codes exactly, case included. Every function returns copies.
package lists

import (
	"embed"
	"encoding/json"
	"slices"
	"sync"
)

//go:embed data/*.json
var files embed.FS

// Entry is one code with its names. NameAr is empty when ETA gives none.
type Entry struct {
	Code   string
	NameEn string
	NameAr string
}

// TaxSubtype is a tax subtype and the code of the tax type it belongs to,
// which is in TaxTypes or in NonTaxableTaxTypes.
type TaxSubtype struct {
	Entry
	TaxType string
}

// record reads every file: encoding/json matches the differing key casings
// ("code"/"Code", "desc_en"/"Desc_en") without regard to case.
type record struct {
	Code    string `json:"code"`
	En      string `json:"desc_en"`
	Ar      string `json:"desc_ar"`
	TaxType string `json:"TaxtypeReference"`
}

type table[T any] struct {
	all    []T
	byCode map[string]int // first occurrence
}

func (t table[T]) list() []T { return slices.Clone(t.all) }

func (t table[T]) find(code string) (T, bool) {
	if i, ok := t.byCode[code]; ok {
		return t.all[i], true
	}
	var zero T
	return zero, false
}

// load decodes a file on first use. The files are embedded and tested, so a
// failure is a broken build.
func load[T any](name string, convert func(record) T) func() table[T] {
	return sync.OnceValue(func() table[T] {
		raw, err := files.ReadFile("data/" + name + ".json")
		if err != nil {
			panic("lists: " + err.Error())
		}
		var records []record
		if err := json.Unmarshal(raw, &records); err != nil {
			panic("lists: " + name + ": " + err.Error())
		}
		t := table[T]{all: make([]T, len(records)), byCode: make(map[string]int, len(records))}
		for i, r := range records {
			t.all[i] = convert(r)
			if _, seen := t.byCode[r.Code]; !seen {
				t.byCode[r.Code] = i
			}
		}
		return t
	})
}

func entry(r record) Entry { return Entry{Code: r.Code, NameEn: r.En, NameAr: r.Ar} }

func subtype(r record) TaxSubtype { return TaxSubtype{Entry: entry(r), TaxType: r.TaxType} }

// These only cache what is embedded; nothing can change what they hold.
var (
	taxTypes    = load("TaxTypes", entry)
	nonTaxable  = load("NonTaxableTaxTypes", entry)
	taxSubtypes = load("TaxSubtypes", subtype)
	unitTypes   = load("UnitTypes", entry)
	countries   = load("CountryCodes", entry)
	activities  = load("ActivityCodes", entry)
	currencies  = load("CurrencyCodes", entry)
)

// TaxTypes lists the taxable tax types (T1 to T12).
func TaxTypes() []Entry { return taxTypes().list() }

// TaxType finds a taxable tax type.
func TaxType(code string) (Entry, bool) { return taxTypes().find(code) }

// NonTaxableTaxTypes lists the non-taxable tax types (T13 to T20).
func NonTaxableTaxTypes() []Entry { return nonTaxable().list() }

// NonTaxableTaxType finds a non-taxable tax type.
func NonTaxableTaxType(code string) (Entry, bool) { return nonTaxable().find(code) }

// TaxSubtypes lists the subtypes of all tax types.
func TaxSubtypes() []TaxSubtype { return taxSubtypes().list() }

// FindTaxSubtype finds a tax subtype.
func FindTaxSubtype(code string) (TaxSubtype, bool) { return taxSubtypes().find(code) }

// SubtypesOf lists the subtypes of a tax type, nil for an unknown one.
func SubtypesOf(taxType string) []TaxSubtype {
	var out []TaxSubtype
	for _, s := range taxSubtypes().all {
		if s.TaxType == taxType {
			out = append(out, s)
		}
	}
	return out
}

// UnitTypes lists the units of measure.
func UnitTypes() []Entry { return unitTypes().list() }

// UnitType finds a unit of measure.
func UnitType(code string) (Entry, bool) { return unitTypes().find(code) }

// Countries lists the country codes.
func Countries() []Entry { return countries().list() }

// Country finds a country by its two letter code.
func Country(code string) (Entry, bool) { return countries().find(code) }

// ActivityCodes lists the taxpayer activity codes.
func ActivityCodes() []Entry { return activities().list() }

// ActivityCode finds an activity code.
func ActivityCode(code string) (Entry, bool) { return activities().find(code) }

// Currencies lists the currency codes.
func Currencies() []Entry { return currencies().list() }

// Currency finds a currency by its three letter code.
func Currency(code string) (Entry, bool) { return currencies().find(code) }

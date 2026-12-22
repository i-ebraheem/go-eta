package lists

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"maps"
	"strings"
	"testing"
)

//go:embed data/SOURCE
var source string

func all() map[string][]Entry {
	subs := []Entry{}
	for _, s := range TaxSubtypes() {
		subs = append(subs, s.Entry)
	}
	return map[string][]Entry{
		"TaxTypes": TaxTypes(), "NonTaxableTaxTypes": NonTaxableTaxTypes(), "TaxSubtypes": subs,
		"UnitTypes": UnitTypes(), "CountryCodes": Countries(), "ActivityCodes": ActivityCodes(),
		"CurrencyCodes": Currencies(),
	}
}

func TestCountsAndDuplicates(t *testing.T) {
	want := map[string]int{"TaxTypes": 12, "NonTaxableTaxTypes": 8, "TaxSubtypes": 56, "UnitTypes": 144,
		"CountryCodes": 251, "ActivityCodes": 435, "CurrencyCodes": 180}
	// Upstream lists ST twice. Anything else is new and must be looked at.
	known := map[string]int{"UnitTypes/ST": 2}
	dups := map[string]int{}
	for name, list := range all() {
		if len(list) != want[name] {
			t.Errorf("%s has %d entries, want %d", name, len(list), want[name])
		}
		seen := map[string]int{}
		for _, e := range list {
			if e.Code == "" || e.Code != strings.TrimSpace(e.Code) || e.NameEn == "" {
				t.Errorf("%s: bad entry %+v", name, e)
			}
			if seen[e.Code]++; seen[e.Code] > 1 {
				dups[name+"/"+e.Code] = seen[e.Code]
			}
		}
	}
	if !maps.Equal(dups, known) {
		t.Errorf("duplicate codes %v, want %v", dups, known)
	}
}

func TestLookups(t *testing.T) {
	for _, c := range []struct {
		find       func(string) (Entry, bool)
		code, name string
	}{
		{TaxType, "T1", "Value added tax"},
		{NonTaxableTaxType, "T13", "Stamping tax (percentage)"},
		{UnitType, "EA", "each (ST) ( ST )"},
		{UnitType, "KGM", "Kilogram ( KG )"},
		{UnitType, "KG", "Keg"},
		{UnitType, "ST", "Ton (short,2000 lb)"},
		{Country, "EG", "Egypt"},
		{Currency, "EGP", "Egyptian Pound"},
		{ActivityCode, "0112", "Cultivation of rice"},
	} {
		if e, ok := c.find(c.code); !ok || e.Code != c.code || e.NameEn != c.name {
			t.Errorf("%s: %+v %v", c.code, e, ok)
		}
	}
	for code, name := range map[string]string{"V009": "General Item sales", "V003": "Exempted good or service"} {
		s, ok := FindTaxSubtype(code)
		if !ok || s.TaxType != "T1" || s.NameEn != name || s.NameAr == "" {
			t.Errorf("%s: %+v %v", code, s, ok)
		}
	}
	if e, _ := Country("EG"); e.NameAr != "مصر" {
		t.Errorf("Arabic name %q", e.NameAr)
	}
	if _, ok := UnitType("ea"); ok {
		t.Error("lookup should be exact")
	}
	if e, ok := Country("??"); ok || e != (Entry{}) {
		t.Error("unknown code found")
	}
}

func TestSubtypeLinks(t *testing.T) {
	n := 0
	for _, list := range [][]Entry{TaxTypes(), NonTaxableTaxTypes()} {
		for _, tt := range list {
			subs := SubtypesOf(tt.Code)
			if len(subs) == 0 {
				t.Errorf("%s has no subtypes", tt.Code)
			}
			n += len(subs)
		}
	}
	if n != len(TaxSubtypes()) {
		t.Errorf("%d of %d subtypes belong to a known tax type", n, len(TaxSubtypes()))
	}
	if SubtypesOf("T99") != nil {
		t.Error("unknown tax type has subtypes")
	}
}

func TestCopies(t *testing.T) {
	a := TaxTypes()
	a[0].Code = "broken"
	s := SubtypesOf("T1")
	s[0].TaxType = "broken"
	u := TaxSubtypes()
	u[0] = TaxSubtype{}
	if TaxTypes()[0].Code != "T1" || SubtypesOf("T1")[0].TaxType != "T1" || TaxSubtypes()[0].Code != "V001" {
		t.Error("shared state was changed")
	}
}

// The data must stay as downloaded.
func TestSourceHashes(t *testing.T) {
	src, err := files.ReadFile("data/TaxTypes.json")
	if err != nil || !bytes.Contains(src, []byte("\r\n")) {
		t.Fatal("line endings were converted", err)
	}
	for name := range all() {
		raw, err := files.ReadFile("data/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		if !strings.Contains(source, name+".json  "+hex.EncodeToString(sum[:])) {
			t.Errorf("%s.json differs from data/SOURCE", name)
		}
	}
}

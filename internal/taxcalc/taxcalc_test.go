package taxcalc

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/i-ebraheem/go-eta"
)

// The official sample invoice is reproduced: the T1, T2 and T4 amounts, the
// taxable fees and the line totals, with T3 and the fees declared.
func TestOfficialInvoiceSample(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/one-doc.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		InvoiceLines []struct {
			NetTotal, Total, ValueDifference, ItemsDiscount, TotalTaxableFees eta.Amount
			TaxableItems                                                      []struct {
				TaxType, SubType string
				Amount, Rate     eta.Amount
			}
		}
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.InvoiceLines) != 2 {
		t.Fatal(err)
	}
	for i, l := range doc.InvoiceLines {
		line := Line{Net: l.NetTotal, ValueDifference: l.ValueDifference, ItemsDiscount: l.ItemsDiscount, T2IncludesT3: true}
		for _, x := range l.TaxableItems {
			tax := Tax{Type: x.TaxType, SubType: x.SubType, Rate: x.Rate}
			if !slices.Contains([]string{"T1", "T2", "T4"}, x.TaxType) {
				tax.Fixed = x.Amount
			}
			line.Taxes = append(line.Taxes, tax)
		}
		res := Compute("l", line, func(field, code, msg string) { t.Error(field, code, msg) })
		for j, x := range l.TaxableItems {
			if got := res.Amounts[j].Round(2); got != x.Amount {
				t.Errorf("line %d %s = %s, sample %s", i, x.TaxType, got, x.Amount)
			}
		}
		// The sample sums taxes already rounded to 2 places.
		off := res.Total.Sub(l.Total)
		if off.Cmp(eta.MustAmount("0.01")) > 0 || off.Cmp(eta.MustAmount("-0.01")) < 0 || res.Fees.Round(2) != l.TotalTaxableFees {
			t.Errorf("line %d total %s fees %s, sample %s %s", i, res.Total, res.Fees, l.Total, l.TotalTaxableFees)
		}
	}
}

func TestBasesAndRefusals(t *testing.T) {
	a := eta.MustAmount
	taxes := []Tax{
		{Type: "T1", SubType: "a", Rate: a("10")}, {Type: "T2", SubType: "b", Rate: a("10")},
		{Type: "T3", SubType: "c", Fixed: a("50")}, {Type: "T4", SubType: "d", Rate: a("5")},
		{Type: "T12", SubType: "e", Fixed: a("20")}, {Type: "T13", SubType: "f", Fixed: a("7")},
	}
	l := Line{Net: a("100"), ValueDifference: a("-10"), ItemsDiscount: a("4"), Taxes: taxes}
	fail := func(field, code, msg string) { t.Error(field, code, msg) }
	res := Compute("l", l, fail)
	// receipts: T2 = 10% of (100+20-10), T1 = 10% of (110+50+11)
	want := []eta.Amount{a("17.1"), a("11"), a("50"), a("4.8"), a("20"), a("7")}
	if !slices.Equal(res.Amounts, want) || res.Fees != a("20") || res.Total != a("196.3") {
		t.Errorf("%v %s %s", res.Amounts, res.Fees, res.Total)
	}
	l.T2IncludesT3 = true
	if res = Compute("l", l, fail); res.Amounts[1] != a("16") || res.Amounts[0] != a("17.6") {
		t.Errorf("invoice bases %v", res.Amounts)
	}

	got := map[string]string{}
	Compute("l", Line{Net: a("10"), Taxes: []Tax{
		{Type: "T3", SubType: "x", Rate: a("1")}, {Type: "T5", SubType: "x", Rate: a("1")},
		{Type: "T1", SubType: "x", Fixed: a("1")}, {Type: "T1", SubType: "x"}, {Type: "T21", SubType: "x"}, {Type: "T2"},
	}}, func(field, code, _ string) { got[field] = code })
	for field, code := range map[string]string{
		"l.taxes[0].rate": CodeNotAllowed, "l.taxes[1].fixed": CodeUnsupported, "l.taxes[2].fixed": CodeNotAllowed,
		"l.taxes[3].type": CodeDuplicate, "l.taxes[4].type": CodeInvalid, "l.taxes[5].subType": CodeRequired,
	} {
		if got[field] != code {
			t.Errorf("%s = %q, want %q", field, got[field], code)
		}
	}
}

func TestTaxTypeForm(t *testing.T) {
	for _, good := range []string{"T1", "T9", "T10", "T20"} {
		if number(good) == 0 {
			t.Errorf("%q refused", good)
		}
	}
	for _, bad := range []string{"", "T", "T0", "T+5", "T-1", "T-0", "T05", "T 5", "T5 ", "T21", "t1", "T1.0", "T1_0"} {
		if n := number(bad); n != 0 {
			t.Errorf("%q read as %d", bad, n)
		}
	}
}

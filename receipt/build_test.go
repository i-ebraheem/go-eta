package receipt_test

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/receipt"
)

func amt(s string) eta.Amount { return eta.MustAmount(s) }

var issued = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func vat14() []receipt.Tax { return []receipt.Tax{{Type: "T1", SubType: "V009", Rate: amt("14")}} }
func exempt() []receipt.Tax {
	return []receipt.Tax{{Type: "T1", SubType: "V003"}}
}

func line(qty, price string, taxes []receipt.Tax) receipt.Line {
	return receipt.Line{InternalCode: "P1", Description: "Panadol", ItemType: "EGS", ItemCode: "EG-123456789-P1",
		UnitType: "EA", Quantity: amt(qty), UnitPrice: amt(price), TaxInclusive: true, Taxes: taxes}
}

func input(lines ...receipt.Line) receipt.Input {
	return receipt.Input{
		Kind: receipt.Sale, Number: "R-1", IssuedAt: issued,
		Seller: receipt.Seller{RIN: "123456789", CompanyTradeName: "Shop", BranchCode: "0", DeviceSerialNumber: "POS1",
			ActivityCode: "4772", BranchAddress: receipt.Address{Country: "EG", Governate: "Cairo", RegionCity: "Nasr City",
				Street: "Street", BuildingNumber: "1"}},
		Lines: lines,
	}
}

func build(t *testing.T, in receipt.Input) *receipt.Built {
	t.Helper()
	b, err := receipt.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTotals(t *testing.T) {
	for name, c := range map[string]struct {
		lines                   []receipt.Line
		sales, total, tax       string
		taxTotals, taxableItems int
	}{
		"exempt": {[]receipt.Line{line("2", "12.5", exempt())}, "25", "25", "0", 0, 1},
		"vat":    {[]receipt.Line{line("3", "11.40", vat14())}, "30", "34.2", "4.2", 1, 1},
		"mixed":  {[]receipt.Line{line("3", "11.40", vat14()), line("1", "10", exempt())}, "40", "44.2", "4.2", 1, 1},
	} {
		b := build(t, input(c.lines...))
		d := b.Doc
		if d.TotalSales != amt(c.sales) || d.NetAmount != amt(c.sales) || b.Total != amt(c.total) ||
			len(d.TaxTotals) != c.taxTotals || d.ItemData[0].TaxableItems[0].Amount != amt(c.tax) ||
			len(d.ItemData[0].TaxableItems) != c.taxableItems {
			t.Errorf("%s: %s", name, b.Body)
		}
	}
	item := build(t, input(line("3", "11.40", vat14()))).Doc.ItemData[0]
	if item.UnitPrice != amt("10") || item.NetSale != amt("30") || item.Total != amt("34.2") {
		t.Errorf("%+v", item)
	}
}

func TestKeyOrderAndDefaults(t *testing.T) {
	b := build(t, input(line("1", "11.4", vat14())))
	body := string(b.Body)
	at := 0
	for _, key := range []string{`"header"`, `"dateTimeIssued"`, `"receiptNumber"`, `"uuid"`, `"previousUUID":""`, `"currency"`,
		`"exchangeRate":0`, `"documentType":{"receiptType":"s","typeVersion":"1.2"}`, `"seller"`, `"buyer":{"type":"P"}`,
		`"itemData"`, `"totalSales"`, `"totalCommercialDiscount":0`, `"totalItemsDiscount":0`, `"netAmount"`,
		`"feesAmount":0`, `"totalAmount"`, `"taxTotals"`, `"paymentMethod":"C"`, `"adjustment":0`} {
		i := strings.Index(body[at:], key)
		if i < 0 {
			t.Fatalf("%s missing or out of order in %s", key, body)
		}
		at += i
	}
	in := input(line("1", "11.4", vat14()))
	in.Lines[0].Description = "a <b> & c"
	if !bytes.Contains(build(t, in).Body, []byte("a <b> & c")) {
		t.Error("HTML characters were escaped")
	}
}

func TestDiscountsAndGenericTaxes(t *testing.T) {
	l := line("2", "100", vat14())
	l.TaxInclusive = false
	l.Discounts = []receipt.Discount{{Rate: amt("10"), Description: "promo"}}
	l.AdditionalDiscount = &receipt.Discount{Rate: amt("10"), Description: "extra"}
	l.ItemDiscounts = []receipt.Discount{{Amount: amt("2"), Description: "item"}}
	l.AdditionalItemDiscount = &receipt.Discount{Rate: amt("10"), Description: "more"}
	l.ValueDifference = amt("8")
	l.Taxes = append(l.Taxes, receipt.Tax{Type: "T4", SubType: "W001", Rate: amt("1")},
		receipt.Tax{Type: "T3", SubType: "Tbl02", Fixed: amt("5")})
	in := input(l)
	in.ExtraDiscounts = []receipt.Discount{{Rate: amt("10"), Description: "loyalty"}}
	b := build(t, in)
	item := b.Doc.ItemData[0]
	// sale 200; discounts 20, then 10% of 180 = 18: net 162; item discounts 2, then 10% of 160 = 16.
	// T1 = 14% of (162+8+5) = 24.5; T4 = 1% of (162-18) = 1.44.
	if item.NetSale != amt("162") || item.Total != amt("172.06") || b.Total != amt("155.86") ||
		b.Doc.TotalCommercialDiscount != amt("38") || b.Doc.TotalItemsDiscount != amt("18") {
		t.Errorf("%s", b.Body)
	}
	var types []string
	for _, x := range b.Doc.TaxTotals {
		types = append(types, x.TaxType+"="+x.Amount.String())
	}
	if !slices.Equal(types, []string{"T1=24.5", "T3=5", "T4=1.44"}) {
		t.Errorf("%v", types)
	}
}

func fields(t *testing.T, in receipt.Input) map[string]string {
	t.Helper()
	b, err := receipt.Build(in)
	var errs eta.FieldErrors
	if b != nil || !errors.As(err, &errs) {
		t.Fatalf("expected field errors, got %v", err)
	}
	out := map[string]string{}
	for _, e := range errs {
		out[e.Field] = e.Code
	}
	return out
}

func TestValidation(t *testing.T) {
	one := line("1", "10", vat14())
	for name, c := range map[string]struct {
		change      func(*receipt.Input)
		field, code string
	}{
		"short RIN":    {func(in *receipt.Input) { in.Seller.RIN = "123" }, "seller.rin", "invalid"},
		"no lines":     {func(in *receipt.Input) { in.Lines = nil }, "lines", "out_of_range"},
		"zero qty":     {func(in *receipt.Input) { in.Lines[0].Quantity = amt("0") }, "lines[0].quantity", "not_positive"},
		"301 lines":    {func(in *receipt.Input) { in.Lines = slices.Repeat([]receipt.Line{one}, 301) }, "lines", "out_of_range"},
		"big total":    {func(in *receipt.Input) { in.Lines[0].UnitPrice = amt("25000") }, "buyer.id", "buyer_required"},
		"return":       {func(in *receipt.Input) { in.Kind = receipt.Return }, "referenceUUID", "required"},
		"RWR reason":   {func(in *receipt.Input) { in.Kind = receipt.ReturnWithoutReference }, "documentUseReason", "required"},
		"RWR date":     {func(in *receipt.Input) { in.Kind = receipt.ReturnWithoutReference }, "salesIssuedAt", "required"},
		"sale ref":     {func(in *receipt.Input) { in.ReferenceUUID = strings.Repeat("a", 64) }, "referenceUUID", "not_allowed"},
		"bad previous": {func(in *receipt.Input) { in.PreviousUUID = "x" }, "previousUUID", "invalid"},
		"B buyer":      {func(in *receipt.Input) { in.Buyer = receipt.Buyer{Type: "B", ID: "1"} }, "buyer.id", "invalid"},
		"payment":      {func(in *receipt.Input) { in.PaymentMethod = "cash" }, "paymentMethod", "invalid"},
		"inclusive T3": {func(in *receipt.Input) {
			in.Lines[0].Taxes = append(vat14(), receipt.Tax{Type: "T3", SubType: "x"})
		}, "lines[0].taxInclusive", "unsupported"},
		"no tax": {func(in *receipt.Input) { in.Lines[0].Taxes = nil }, "lines[0].taxes", "required"},
	} {
		in := input(one)
		c.change(&in)
		if got := fields(t, in); got[c.field] != c.code {
			t.Errorf("%s: %v", name, got)
		}
	}
	in := input(line("1", "25000", exempt()))
	in.Buyer = receipt.Buyer{ID: "29001010123456", Name: "A"}
	build(t, in)
	in = input(one)
	in.Kind, in.DocumentUseReason, in.SalesIssuedAt = receipt.ReturnWithoutReference, "I", issued
	if b := build(t, in); b.Doc.DocumentType.ReceiptType != "RWR" {
		t.Errorf("%s", b.Body)
	}
}

func TestCleanStrings(t *testing.T) {
	in := input(line("1", "10", vat14()))
	in.Lines[0].Description = "a\"b\\c\nd\u2028e\xff"
	if got := build(t, in).Doc.ItemData[0].Description; got != "a b c d e " {
		t.Errorf("%q", got)
	}
	in.Quirks.KeepSpecialCharacters = true
	if got := build(t, in).Doc.ItemData[0].Description; got != "a\"b\\c\nd\u2028e " {
		t.Errorf("%q", got)
	}
}

func TestSubTypeAndCountryReachNoSpecialCharacters(t *testing.T) {
	in := input(line("1", "10", vat14()))
	in.Lines[0].Taxes[0].SubType = "V0\"09"
	b := build(t, in)
	if got := b.Doc.ItemData[0].TaxableItems[0].SubType; got != "V0 09" {
		t.Errorf("subType %q", got)
	}
	in.Lines[0].Taxes[0].SubType = "\""
	if got := fields(t, in); got["lines[0].taxes[0].subType"] != "required" {
		t.Errorf("%v", got)
	}
	for _, country := range []string{"E\"", "E\\", "E ", "12", "é"} {
		in := input(line("1", "10", vat14()))
		in.Seller.BranchAddress.Country = country
		if got := fields(t, in); got["seller.branchAddress.country"] != "invalid" {
			t.Errorf("%q: %v", country, got)
		}
	}
	in = input(line("1", "10", vat14()))
	in.Seller.BranchAddress.Country = "eg"
	if got := build(t, in).Doc.Seller.BranchAddress.Country; got != "EG" {
		t.Errorf("%q", got)
	}
}

func TestUUIDAndQuirks(t *testing.T) {
	in := input(line("1", "10", exempt()))
	a, b := build(t, in), build(t, in)
	if a.UUID != b.UUID || len(a.UUID) != 64 || strings.ToLower(a.UUID) != a.UUID || !bytes.Equal(a.Body, b.Body) {
		t.Fatal("not deterministic")
	}
	again, err := receipt.UUID(a.Doc, receipt.Quirks{})
	if err != nil || again != a.UUID || a.Doc.Header.UUID != a.UUID {
		t.Fatalf("uuid of the built document: %s %v", again, err)
	}
	blank := bytes.Replace(a.Body, []byte(a.UUID), nil, 1)
	if text, _ := eta.Serialize(blank); !strings.Contains(text, `"UUID"""`) {
		t.Errorf("no empty uuid pair in %s", text)
	}
	other := in
	other.Number = "R-2"
	if build(t, other).UUID == a.UUID {
		t.Error("another receipt has the same uuid")
	}
	for name, q := range map[string]receipt.Quirks{
		"upper type": {UpperCaseReceiptType: true}, "upper uuid": {UpperCaseUUID: true},
		"no empty uuid": {OmitEmptyUUIDFromHash: true}, "no exempt item": {OmitExemptTaxItem: true},
	} {
		x := in
		x.Quirks = q
		if got := build(t, x); got.UUID == a.UUID {
			t.Errorf("%s changes nothing", name)
		}
	}
	in.Kind, in.ReferenceUUID, in.Quirks.ReturnType = receipt.Return, a.UUID, "SR"
	if got := build(t, in).Doc.DocumentType.ReceiptType; got != "SR" {
		t.Errorf("return type %s", got)
	}
}

func TestQR(t *testing.T) {
	got := receipt.QR("https://preprod.invoicing.eta.gov.eg", "abc", issued, amt("34.2"), "123456789", receipt.Quirks{})
	want := "https://preprod.invoicing.eta.gov.eg/receipts/search/abc/share/2026-01-02T03:04Z#Total:34.200,IssuerRIN:123456789"
	if got != want {
		t.Errorf("%s", got)
	}
	got = receipt.QR("https://p/", "abc", issued, amt("5"), "1", receipt.Quirks{QRKeepSeconds: true})
	if got != "https://p/receipts/search/abc/share/2026-01-02T03:04:05Z#Total:5.000,IssuerRIN:1" {
		t.Errorf("%s", got)
	}
	// The example on the SDK's Receipt Issuance FAQ, byte for byte.
	const example = "http://invoicing.eta.gov.eg/receipts/search/68e656b251e67e8358bef8483ab0d51c6619f3e7a1a9f0e75838d41ff368f320/share/2022-02-19T02:00Z#Total:1000.000,IssuerRIN:674859545"
	got = receipt.QR("http://invoicing.eta.gov.eg", "68e656b251e67e8358bef8483ab0d51c6619f3e7a1a9f0e75838d41ff368f320",
		time.Date(2022, 2, 19, 4, 0, 0, 0, time.FixedZone("Cairo", 2*3600)), amt("1000"), "674859545", receipt.Quirks{})
	if got != example {
		t.Errorf("%s", got)
	}
}

// exact5 rounds a rational to 5 decimals, half away from zero.
func exact5(r *big.Rat) *big.Rat {
	n := new(big.Int).Mul(r.Num(), big.NewInt(100000))
	q, m := new(big.Int).QuoRem(n, r.Denom(), new(big.Int))
	if m.Abs(m).Lsh(m, 1).Cmp(r.Denom()) >= 0 {
		q.Add(q, big.NewInt(int64(r.Sign())))
	}
	return new(big.Rat).SetFrac(q, big.NewInt(100000))
}

func rat(a eta.Amount) *big.Rat {
	r, _ := new(big.Rat).SetString(a.String())
	return r
}

func float5(v float64) float64 { return math.Round(v*1e5) / 1e5 }

// Compares Build with a float64 version of the usual point-of-sale formula and
// with exact rational arithmetic, over a range of prices and quantities.
func TestDifferentialAgainstFloatReference(t *testing.T) {
	quantities := []string{"1", "2", "3", "7", "12", "99", "0.5", "0.333", "1.125", "2.675"}
	// Each quantity, taxed or not, is a parallel subtest over all the prices.
	type result struct {
		compared, differences int
		cents                 int // price of the first difference
		example               string
	}
	results := make([]result, 2*len(quantities))
	run := func(t *testing.T, quantity string, taxed bool, res *result) {
		q, _ := strconv.ParseFloat(quantity, 64)
		for cents := 1; cents <= 100000; cents += 97 {
			price := strconv.Itoa(cents/100) + "." + strconv.Itoa(100 + cents%100)[1:]
			p, _ := strconv.ParseFloat(price, 64)
			taxes, rate := exempt(), 0.0
			if taxed {
				taxes, rate = vat14(), 0.14
			}
			unit := float5(p / (1 + rate))
			net := float5(q * unit)
			tax := float5(net * rate)
			reference := []float64{unit, net, tax, float5(net + tax)}

			eRate := big.NewRat(100, 100)
			if taxed {
				eRate = big.NewRat(114, 100)
			}
			eUnit := exact5(new(big.Rat).Quo(rat(amt(price)), eRate))
			eNet := exact5(new(big.Rat).Mul(rat(amt(quantity)), eUnit))
			eTax := exact5(new(big.Rat).Mul(eNet, new(big.Rat).Sub(eRate, big.NewRat(1, 1))))
			exact := []*big.Rat{eUnit, eNet, eTax, new(big.Rat).Add(eNet, eTax)}

			in := input(line(quantity, price, taxes))
			in.NoBuyerIDCheck = true // the larger totals need no buyer here
			b := build(t, in)
			item := b.Doc.ItemData[0]
			ours := []eta.Amount{item.UnitPrice, item.NetSale, item.TaxableItems[0].Amount, item.Total}
			for i, o := range ours {
				res.compared++
				if rat(o).Cmp(exact[i]) != 0 {
					t.Fatalf("price %s x %s: value %d is %s, exact %s", price, quantity, i, o, exact[i].FloatString(5))
				}
				if f := amt(strconv.FormatFloat(reference[i], 'f', 5, 64)); f != o {
					res.differences++
					if res.example == "" {
						res.cents = cents
						res.example = price + " x " + quantity + ": float " + f.String() + ", exact " + o.String()
					}
				}
			}
		}
	}
	t.Run("cases", func(t *testing.T) { // returns when every subtest has
		for i := range results {
			quantity, taxed := quantities[i/2], i%2 == 0
			t.Run(fmt.Sprintf("qty=%s,taxed=%t", quantity, taxed), func(t *testing.T) {
				t.Parallel()
				run(t, quantity, taxed, &results[i])
			})
		}
	})
	var compared, differences, first int
	example := ""
	for _, r := range results {
		compared, differences = compared+r.compared, differences+r.differences
		if r.example != "" && (example == "" || r.cents < first) {
			first, example = r.cents, r.example
		}
	}
	// 1031 prices, 10 quantities, taxed and exempt, 4 values each.
	if !t.Failed() && compared != 1031*10*2*4 {
		t.Errorf("%d values compared", compared)
	}
	t.Logf("%d values compared, %d differ from the float64 reference (Build matched exact arithmetic in all); first: %s",
		compared, differences, example)
}

// A currency code is three letters, not just three characters.
func TestCurrencyIsThreeLetters(t *testing.T) {
	for _, bad := range []string{"E1P", "U$D", "U D", "€"} {
		for _, rate := range []string{"0", "50"} {
			in := input(line("1", "10", vat14()))
			in.Currency, in.ExchangeRate = bad, amt(rate)
			if got := fields(t, in); len(got) != 1 || got["currency"] != "invalid" {
				t.Errorf("%q rate %s: %v", bad, rate, got)
			}
		}
	}
	in := input(line("1", "10", vat14()))
	in.Currency, in.ExchangeRate = " usd ", amt("50")
	if got := build(t, in).Doc.Header.Currency; got != "USD" {
		t.Errorf("%q", got)
	}
}

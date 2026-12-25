package invoice_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/invoice"
)

func amt(s string) eta.Amount  { return eta.MustAmount(s) }
func ptr(s string) *eta.Amount { a := amt(s); return &a }
func vat(booked *eta.Amount) []invoice.TaxInput {
	return []invoice.TaxInput{{Type: "T1", SubType: "V009", Rate: amt("14"), Amount: booked}}
}

// testInput is an EGP invoice with booked 2-decimal line values.
func testInput() invoice.Input {
	addr := invoice.PartyAddress{Country: "eg", Governate: "Cairo", RegionCity: "Nasr City", Street: "Street", BuildingNumber: "12"}
	issuerAddr := addr
	issuerAddr.BranchID = "0"
	return invoice.Input{
		Type: invoice.TypeInvoice, IssuedAt: time.Date(2026, 3, 1, 8, 30, 0, 0, time.FixedZone("EET", 2*3600)),
		ActivityCode: "2591", InternalID: "INV/2026/00001",
		Issuer:        invoice.Party{Type: "B", ID: "113317713", Name: "Issuer Co", Address: issuerAddr},
		Receiver:      invoice.Party{Type: "B", ID: "200300400", Name: "Receiver Co", Address: issuerAddr},
		ExtraDiscount: amt("10"),
		Lines: []invoice.LineInput{
			{Description: "Steel sheet", ItemType: "EGS", ItemCode: "EG-113317713-SH1", UnitType: "KGM", InternalCode: "SH-1",
				Quantity: amt("1234.567"), UnitPrice: amt("45.5"), DiscountRate: amt("2.5"),
				Net: ptr("54768.48"), Taxes: vat(ptr("7667.59"))},
			{Description: "Cutting", ItemType: "EGS", ItemCode: "EG-113317713-GEN", UnitType: "EA",
				Quantity: amt("3"), UnitPrice: amt("333.3333"), Net: ptr("1000"), Taxes: vat(ptr("140"))},
		},
	}
}

func equal(t *testing.T, what string, got eta.Amount, want string) {
	t.Helper()
	if got != amt(want) {
		t.Errorf("%s = %s, want %s", what, got, want)
	}
}

func TestBuildKeepsBookedValues(t *testing.T) {
	doc, err := invoice.Build(testInput())
	if err != nil {
		t.Fatal(err)
	}
	if doc.DocumentType != "I" || doc.DocumentTypeVersion != "1.0" || doc.DateTimeIssued != "2026-03-01T06:30:00Z" {
		t.Errorf("header %+v", doc)
	}
	if doc.Issuer.Address.BranchID != "0" || doc.Issuer.Address.Country != "EG" || doc.Receiver.Address.BranchID != "" {
		t.Errorf("parties %+v %+v", doc.Issuer, doc.Receiver)
	}
	l0, l1 := doc.InvoiceLines[0], doc.InvoiceLines[1]
	equal(t, "salesTotal 0", l0.SalesTotal, "56172.7985")
	equal(t, "discount 0", l0.Discount.Amount, "1404.3185") // absorbs the booked rounding
	equal(t, "netTotal 0", l0.NetTotal, "54768.48")
	equal(t, "tax 0", l0.TaxableItems[0].Amount, "7667.59")
	equal(t, "total 0", l0.Total, "62436.07")
	// without a discount the sales total is the net itself
	equal(t, "salesTotal 1", l1.SalesTotal, "1000")
	equal(t, "netTotal 1", l1.NetTotal, "1000")
	if l1.Discount != nil {
		t.Errorf("discount %+v", l1.Discount)
	}
	equal(t, "totalSalesAmount", doc.TotalSalesAmount, "57172.7985")
	equal(t, "totalDiscountAmount", doc.TotalDiscountAmount, "1404.3185")
	equal(t, "netAmount", doc.NetAmount, "55768.48")
	equal(t, "extraDiscountAmount", doc.ExtraDiscountAmount, "10")
	equal(t, "totalAmount", doc.TotalAmount, "63566.07") // the booked invoice total
	equal(t, "taxTotals", doc.TaxTotals[0].Amount, "7807.59")

	b, err := doc.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{`"internalID":"INV/2026/00001"`, `"branchID":"0"`, `"taxpayerActivityCode":"2591"`,
		`"amountEGP":45.5`, `"quantity":1234.567`, `"valueDifference":0`} {
		if !strings.Contains(s, want) {
			t.Errorf("JSON lacks %s", want)
		}
	}
	for _, not := range []string{"amountSold", "references", "signatures", "\n"} {
		if strings.Contains(s, not) {
			t.Errorf("JSON has %q", not)
		}
	}
}

// When rounding puts the booked net above quantity x price, the discount is
// never negative.
func TestBuildBookedNetAboveGross(t *testing.T) {
	in := testInput()
	in.Lines = in.Lines[1:]
	in.Lines[0].DiscountRate = amt("0.00001")
	doc, err := invoice.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	l := doc.InvoiceLines[0]
	equal(t, "salesTotal", l.SalesTotal, "1000")
	equal(t, "discount", l.Discount.Amount, "0")
	equal(t, "rate", l.Discount.Rate, "0.00001")
}

func TestBuildComputedEGP(t *testing.T) {
	in := testInput()
	for i := range in.Lines {
		in.Lines[i].Net, in.Lines[i].Taxes = nil, vat(nil)
	}
	doc, err := invoice.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	l := doc.InvoiceLines[0]
	equal(t, "salesTotal", l.SalesTotal, "56172.7985")
	equal(t, "discount", l.Discount.Amount, "1404.31996")
	equal(t, "netTotal", l.NetTotal, "54768.47854")
	equal(t, "tax", l.TaxableItems[0].Amount, "7667.587")
	equal(t, "total", l.Total, "62436.06554")
}

func TestBuildForeignCurrency(t *testing.T) {
	in := testInput()
	in.Currency, in.ExchangeRate = "usd", amt("48.25")
	for i := range in.Lines {
		in.Lines[i].Net, in.Lines[i].Taxes = nil, vat(nil)
	}
	doc, err := invoice.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	uv := doc.InvoiceLines[0].UnitValue
	if uv.CurrencySold != "USD" || *uv.AmountSold != amt("45.5") || *uv.CurrencyExchangeRate != amt("48.25") {
		t.Errorf("unit value %+v", uv)
	}
	equal(t, "amountEGP", uv.AmountEGP, "2195.375")
	l := doc.InvoiceLines[0]
	equal(t, "salesTotal", l.SalesTotal, "2710337.52763")
	equal(t, "discount", l.Discount.Amount, "67758.43819")
	equal(t, "netTotal", l.NetTotal, "2642579.08944")
	equal(t, "tax", l.TaxableItems[0].Amount, "369961.07252")
	equal(t, "extraDiscount", doc.ExtraDiscountAmount, "482.5")
	equal(t, "totalSales", doc.TotalSalesAmount, "2758587.52282")
	equal(t, "net", doc.NetAmount, "2690829.08463")
	equal(t, "totalAmount", doc.TotalAmount, "3067062.65648")

	// booked values are EGP only
	in.Lines[0].Net, in.Lines[1].Taxes = ptr("1"), vat(ptr("1"))
	_, err = invoice.Build(in)
	wantCodes(t, err, map[string]string{"lines[0].net": invoice.CodeNotAllowed, "lines[1].taxes[0].amount": invoice.CodeNotAllowed})
}

func TestBuildNotesAndWithholding(t *testing.T) {
	in := testInput()
	in.Type = invoice.TypeCreditNote
	_, err := invoice.Build(in)
	wantCodes(t, err, map[string]string{"references": invoice.CodeRequired})
	in.References = []string{"ORIGUUID"}
	in.Lines[0].Taxes = append(in.Lines[0].Taxes, invoice.TaxInput{Type: "T4", SubType: "W001", Rate: amt("1")})
	doc, err := invoice.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if doc.DocumentType != "C" || len(doc.References) != 1 {
		t.Errorf("%+v", doc)
	}
	equal(t, "line total", doc.InvoiceLines[0].Total, "61888.3852") // 62436.07 - 547.6848
	if len(doc.TaxTotals) != 2 || doc.TaxTotals[1].TaxType != "T4" {
		t.Errorf("taxTotals %+v", doc.TaxTotals)
	}
}

func wantCodes(t *testing.T, err error, want map[string]string) {
	t.Helper()
	var fe eta.FieldErrors
	if !errors.As(err, &fe) {
		t.Fatalf("not field errors: %v", err)
	}
	got := map[string]string{}
	for _, f := range fe {
		got[f.Field] = f.Code
	}
	for field, code := range want {
		if got[field] != code {
			t.Errorf("%s = %q, want %q (%v)", field, got[field], code, err)
		}
	}
}

func TestBuildReportsEverything(t *testing.T) {
	in := testInput()
	in.ActivityCode, in.InternalID, in.Version = "", "", "2.0"
	in.IssuedAt = time.Time{}
	in.Issuer.Address.BranchID = ""
	in.Receiver.Address.Governate, in.Receiver.ID = "", "113317713"
	in.ExchangeRate = amt("2")
	in.Lines[0].Net, in.Lines[0].Taxes = ptr("54000"), vat(ptr("1"))
	in.Lines[1] = invoice.LineInput{ItemType: "X", Quantity: amt("0"), UnitPrice: amt("-1"), DiscountRate: amt("101")}
	in.Lines = append(in.Lines, invoice.LineInput{Description: "d", ItemType: "EGS", ItemCode: "c", UnitType: "EA",
		Quantity: amt("90000000000000"), UnitPrice: amt("90000000000000"),
		Taxes: []invoice.TaxInput{{Type: "T21", SubType: "x"}}})
	doc, err := invoice.Build(in)
	if doc != nil {
		t.Error("a document came with errors")
	}
	wantCodes(t, err, map[string]string{
		"activityCode": "required", "internalID": "required", "version": "invalid", "issuedAt": "required",
		"issuer.address.branchID": "required", "receiver.address.governate": "required", "receiver.id": "same_as_issuer",
		"exchangeRate": "not_allowed", "lines[0].net": "booked_mismatch", "lines[0].taxes[0].amount": "booked_mismatch",
		"lines[1].description": "required", "lines[1].itemType": "invalid", "lines[1].itemCode": "required",
		"lines[1].unitType": "required", "lines[1].quantity": "not_positive", "lines[1].unitPrice": "negative",
		"lines[1].discountRate": "out_of_range", "lines[1].taxes": "required",
		"lines[2]": "overflow", "lines[2].taxes[0].type": "invalid", "totalAmount": "overflow",
	})
}

func TestBuildValueDifferenceItemsDiscountAndFees(t *testing.T) {
	in := testInput()
	in.ExtraDiscount = eta.Amount{}
	in.Lines = []invoice.LineInput{{Description: "d", ItemType: "EGS", ItemCode: "c", UnitType: "EA",
		Quantity: amt("1"), UnitPrice: amt("100"), ValueDifference: amt("10"), ItemsDiscount: amt("5"),
		Taxes: append(vat(nil), invoice.TaxInput{Type: "T5", SubType: "x", Fixed: amt("20")})}}
	doc, err := invoice.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	l := doc.InvoiceLines[0]
	equal(t, "T1", l.TaxableItems[0].Amount, "18.2")
	equal(t, "fees", l.TotalTaxableFees, "20")
	equal(t, "line total", l.Total, "133.2")
	equal(t, "value difference", l.ValueDifference, "10")
	equal(t, "items discount", doc.TotalItemsDiscountAmount, "5")

	in.Lines[0].Taxes = nil
	_, err = invoice.Build(in)
	wantCodes(t, err, map[string]string{"lines[0].taxes": "required"})
	in.Lines[0].NoTax = true
	if doc, err = invoice.Build(in); err != nil || len(doc.TaxTotals) != 0 {
		t.Fatalf("NoTax: %v %+v", err, doc)
	}
}

func TestPersonIDThreshold(t *testing.T) {
	missing := map[string]string{"receiver.id": "required", "receiver.name": "required"}
	build := func(price string, change func(*invoice.Input)) error {
		in := testInput()
		in.Receiver, in.ExtraDiscount = invoice.Party{Type: "P"}, eta.Amount{}
		in.Lines = []invoice.LineInput{{Description: "d", ItemType: "EGS", ItemCode: "c", UnitType: "EA",
			Quantity: amt("1"), UnitPrice: amt(price), NoTax: true}}
		if change != nil {
			change(&in)
		}
		_, err := invoice.Build(in)
		return err
	}
	if invoice.PersonIDThresholdEGP != 25000 {
		t.Fatal(invoice.PersonIDThresholdEGP)
	}
	if err := build("24999.99999", nil); err != nil {
		t.Fatal(err)
	}
	wantCodes(t, build("25000", nil), missing)
	named := func(in *invoice.Input) { in.Receiver.ID, in.Receiver.Name = "29001011234567", "Person" }
	if err := build("25000", named); err != nil {
		t.Fatal(err)
	}
	wantCodes(t, build("1000", func(in *invoice.Input) { in.PersonIDThreshold = amt("1000") }), missing)
	if err := build("25000", func(in *invoice.Input) { in.PersonIDThreshold = amt("50000") }); err != nil {
		t.Fatal(err)
	}
	if err := build("1000000", func(in *invoice.Input) { in.NoPersonIDCheck = true }); err != nil {
		t.Fatal(err)
	}
	wantCodes(t, build("1", func(in *invoice.Input) { in.PersonIDThreshold = amt("-1") }),
		map[string]string{"personIDThreshold": "negative"})
}

func TestValidateIssuer(t *testing.T) {
	in := testInput()
	if err := invoice.ValidateIssuer(in.Issuer, in.ActivityCode); err != nil {
		t.Fatal(err)
	}
	in.Issuer.Address.Country = "eg" // Build upper-cases it
	if err := invoice.ValidateIssuer(in.Issuer, in.ActivityCode); err != nil {
		t.Fatal(err)
	}
	in.Issuer.Address.Country = "E1"
	wantCodes(t, invoice.ValidateIssuer(in.Issuer, in.ActivityCode), map[string]string{"issuer.address.country": "invalid"})
	in.Issuer.Address.Country = "EG"
	in.Issuer.ID = ""
	wantCodes(t, invoice.ValidateIssuer(in.Issuer, ""), map[string]string{"issuer.id": "required", "activityCode": "required"})
}

func TestBuildDiscountAmount(t *testing.T) {
	line := func(qty, price, discount string) invoice.LineInput {
		return invoice.LineInput{Description: "d", ItemType: "EGS", ItemCode: "c", UnitType: "EA",
			Quantity: amt(qty), UnitPrice: amt(price), DiscountAmount: ptr(discount), Taxes: vat(nil)}
	}
	build := func(l invoice.LineInput, change func(*invoice.Input)) (*invoice.Document, error) {
		in := testInput()
		in.ExtraDiscount, in.Lines = eta.Amount{}, []invoice.LineInput{l}
		if change != nil {
			change(&in)
		}
		return invoice.Build(in)
	}
	check := func(t *testing.T, doc *invoice.Document, err error, sales, discount, net, tax string) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		l := doc.InvoiceLines[0]
		equal(t, "sales", l.SalesTotal, sales)
		equal(t, "discount", l.Discount.Amount, discount)
		equal(t, "rate", l.Discount.Rate, "0")
		equal(t, "net", l.NetTotal, net)
		equal(t, "tax", l.TaxableItems[0].Amount, tax)
		equal(t, "total discount", doc.TotalDiscountAmount, discount)
	}

	doc, err := build(line("1", "1000000", "33333.33"), nil)
	check(t, doc, err, "1000000", "33333.33", "966666.67", "135333.3338")
	body, err := doc.Marshal()
	if err != nil || !strings.Contains(string(body), `"discount":{"rate":0,"amount":33333.33}`) {
		t.Errorf("%s %v", body, err)
	}

	// The discount absorbs the booked rounding.
	l := line("3", "33.333", "10")
	l.Net = ptr("90")
	doc, err = build(l, nil)
	check(t, doc, err, "99.999", "9.999", "90", "12.6")
	// A booked net above the sales leaves no negative discount.
	l = line("3", "33.333", "0.001")
	l.Net = ptr("100")
	doc, err = build(l, nil)
	if err != nil || doc.InvoiceLines[0].Discount != nil {
		t.Fatalf("%v %+v", err, doc)
	}
	equal(t, "sales", doc.InvoiceLines[0].SalesTotal, "100")
	l = line("1", "100", "10")
	l.Net = ptr("95")
	_, err = build(l, nil)
	wantCodes(t, err, map[string]string{"lines[0].net": "booked_mismatch"})

	foreign := func(in *invoice.Input) { in.Currency, in.ExchangeRate = "EUR", amt("18.94") }
	doc, err = build(line("2", "10", "1.5"), foreign)
	check(t, doc, err, "378.8", "28.41", "350.39", "49.0546")
	// The whole line, where converting rounds: the price goes down to 0.00001
	// and the discount to 0.00004, above the sales of 0.00003, so it is capped.
	doc, err = build(line("3", "0.00001", "0.00003"), func(in *invoice.Input) { in.Currency, in.ExchangeRate = "EUR", amt("1.4") })
	if err != nil {
		t.Fatal(err)
	}
	capped := doc.InvoiceLines[0]
	if capped.Discount == nil {
		t.Fatalf("%+v", capped)
	}
	equal(t, "sales", capped.SalesTotal, "0.00003")
	equal(t, "discount", capped.Discount.Amount, "0.00003")
	equal(t, "net", capped.NetTotal, "0")

	l = line("1", "100", "10")
	l.DiscountRate = amt("5")
	_, err = build(l, nil)
	wantCodes(t, err, map[string]string{"lines[0].discountAmount": "not_allowed"})
	_, err = build(line("2", "10", "20.00001"), nil)
	wantCodes(t, err, map[string]string{"lines[0].discountAmount": "out_of_range"})
	_, err = build(line("2", "10", "20.00001"), foreign)
	wantCodes(t, err, map[string]string{"lines[0].discountAmount": "out_of_range"})
	_, err = build(line("2", "10", "-1"), nil)
	wantCodes(t, err, map[string]string{"lines[0].discountAmount": "negative"})
}

// Country and currency codes are letters, not just the right length.
func TestBuildRefusesCodesThatAreNotLetters(t *testing.T) {
	for _, bad := range []string{"E1", "E ", "E\"", "é"} {
		in := testInput()
		in.Issuer.Address.Country, in.Receiver.Address.Country = bad, bad
		in.Delivery = &invoice.Delivery{CountryOfOrigin: bad}
		_, err := invoice.Build(in)
		wantCodes(t, err, map[string]string{"issuer.address.country": "invalid",
			"receiver.address.country": "invalid", "delivery.countryOfOrigin": "invalid"})
	}
	for _, bad := range []string{"U1D", "U$D", "U D", "€"} {
		in := testInput()
		in.Currency, in.ExchangeRate = bad, amt("50")
		for i := range in.Lines {
			in.Lines[i].Net, in.Lines[i].Taxes, in.Lines[i].NoTax = nil, nil, true
		}
		_, err := invoice.Build(in)
		var fe eta.FieldErrors
		if !errors.As(err, &fe) || len(fe) != 1 || fe[0].Field != "currency" || fe[0].Code != "invalid" {
			t.Errorf("%q: %v", bad, err)
		}
	}
	in := testInput()
	in.Issuer.Address.Country, in.Delivery = "eg", &invoice.Delivery{CountryOfOrigin: "eg"}
	in.Currency = " egp "
	doc, err := invoice.Build(in)
	if err != nil || doc.Issuer.Address.Country != "EG" || doc.Delivery.CountryOfOrigin != "EG" {
		t.Fatalf("%+v %v", doc, err)
	}
}

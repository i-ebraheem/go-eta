package invoice_test

import (
	"strings"
	"testing"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/invoice"
)

func exportInput(kind string) invoice.Input {
	in := testInput()
	in.Type, in.ServiceDeliveryDate, in.ExtraDiscount = kind, "2026-03-01", eta.Amount{}
	in.Receiver = invoice.Party{Type: "F", ID: "IE8256796U", Name: "Foreign Co", Address: invoice.PartyAddress{
		Country: "ie", Governate: "Leinster", RegionCity: "Dublin", Street: "Street", BuildingNumber: "1"}}
	in.Currency, in.ExchangeRate = "USD", amt("50")
	in.Lines = []invoice.LineInput{{Description: "d", ItemType: "EGS", ItemCode: "c", UnitType: "EA",
		WeightUnitType: "KGM", WeightQuantity: amt("1.2"), Quantity: amt("2"), UnitPrice: amt("10"),
		Taxes: []invoice.TaxInput{{Type: "T1", SubType: "V001"}}}}
	return in
}

func TestBuildExport(t *testing.T) {
	in := exportInput(invoice.TypeExportInvoice)
	in.Payment = &invoice.Payment{BankName: "Bank", SwiftCode: "SW", Terms: "30 days"}
	gross := amt("3")
	in.Delivery = &invoice.Delivery{ExportPort: "Alexandria", CountryOfOrigin: "eg", GrossWeight: &gross}
	doc, err := invoice.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	gross = amt("9") // the document holds its own copy
	body, err := doc.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	// The names and their order are those of the SDK's tables.
	rest := string(body)
	for _, want := range []string{`"documentType":"ei"`, `"dateTimeIssued":`, `"serviceDeliveryDate":"2026-03-01"`,
		`"payment":{"bankName":"Bank","swiftCode":"SW","terms":"30 days"}`,
		`"delivery":{"exportPort":"Alexandria","countryOfOrigin":"EG","grossWeight":3}`, `"invoiceLines":`,
		`"unitType":"EA","weightUnitType":"KGM","weightQuantity":1.2,"quantity":2`} {
		_, after, ok := strings.Cut(rest, want)
		if !ok {
			t.Fatalf("%s is missing or out of order in %s", want, body)
		}
		rest = after
	}

	for _, kind := range []string{invoice.TypeExportCreditNote, invoice.TypeExportDebitNote} {
		in := exportInput(kind)
		_, err := invoice.Build(in)
		wantCodes(t, err, map[string]string{"references": "required"})
		in.References = []string{"UUID1"}
		doc, err := invoice.Build(in)
		if err != nil || doc.DocumentType != kind || len(doc.References) != 1 || doc.Payment != nil || doc.Delivery != nil {
			t.Fatalf("%s: %+v %v", kind, doc, err)
		}
	}

	in = exportInput(invoice.TypeExportInvoice)
	in.References = []string{"UUID1"}
	in.ServiceDeliveryDate = ""
	in.Receiver.Address.Country = "eg"
	in.Issuer.Address.Country = "SA"
	in.Lines[0].WeightUnitType, in.Lines[0].WeightQuantity = "", eta.Amount{}
	_, err = invoice.Build(in)
	wantCodes(t, err, map[string]string{"references": "not_allowed", "serviceDeliveryDate": "required",
		"receiver.address.country": "invalid", "issuer.address.country": "invalid",
		"lines[0].weightUnitType": "required", "lines[0].weightQuantity": "not_positive"})

	for _, kind := range []string{"B", "P"} {
		in = exportInput(invoice.TypeExportInvoice)
		in.Receiver.Type, in.Receiver.ID = kind, "200300400"
		_, err = invoice.Build(in)
		wantCodes(t, err, map[string]string{"receiver.type": "invalid"})
	}
	in = exportInput(invoice.TypeExportInvoice)
	in.Receiver = invoice.Party{Type: "F", Address: in.Receiver.Address}
	_, err = invoice.Build(in)
	wantCodes(t, err, map[string]string{"receiver.id": "required", "receiver.name": "required"})
	_, err = invoice.Build(exportInput("EI"))
	if err == nil {
		t.Error("EI accepted")
	}
}

func TestBuildDomesticDeliveryFields(t *testing.T) {
	in := testInput()
	plain, err := invoice.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	// Empty objects change nothing.
	in.Payment, in.Delivery = &invoice.Payment{}, &invoice.Delivery{}
	empty, err := invoice.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := plain.Marshal()
	b, _ := empty.Marshal()
	if string(a) != string(b) {
		t.Errorf("%s\n%s", a, b)
	}
	in.ServiceDeliveryDate, in.Payment = "2024-07-17", &invoice.Payment{Terms: "cash"}
	doc, err := invoice.Build(in)
	if err != nil || doc.ServiceDeliveryDate != "2024-07-17" || doc.Payment.Terms != "cash" {
		t.Fatalf("%+v %v", doc, err)
	}
	in.ServiceDeliveryDate = "17/07/2024"
	in.Lines[0].WeightQuantity = amt("1")
	weight := amt("-1")
	in.Delivery = &invoice.Delivery{CountryOfOrigin: "Egypt", NetWeight: &weight}
	_, err = invoice.Build(in)
	wantCodes(t, err, map[string]string{"serviceDeliveryDate": "invalid", "lines[0].weightUnitType": "not_allowed",
		"delivery.countryOfOrigin": "invalid", "delivery.netWeight": "negative"})
}

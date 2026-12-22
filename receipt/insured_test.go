package receipt_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta/receipt"
)

// The bytes of a receipt without a contractor are those from before there was
// one.
func TestNoContractorLeavesTheDocumentUnchanged(t *testing.T) {
	const want = `{"header":{"dateTimeIssued":"2026-01-02T03:04:05Z","receiptNumber":"R-1","uuid":"487e1b56989c5303f4b50bd63838dc0aa8e4af826da66abe82cb9c38d5b21f2f","previousUUID":"","currency":"EGP","exchangeRate":0},"documentType":{"receiptType":"s","typeVersion":"1.2"},"seller":{"rin":"123456789","companyTradeName":"Shop","branchCode":"0","branchAddress":{"country":"EG","governate":"Cairo","regionCity":"Nasr City","street":"Street","buildingNumber":"1"},"deviceSerialNumber":"POS1","activityCode":"4772"},"buyer":{"type":"P"},"itemData":[{"internalCode":"P1","description":"Panadol","itemType":"EGS","itemCode":"EG-123456789-P1","unitType":"EA","quantity":3,"unitPrice":10,"netSale":30,"totalSale":30,"total":34.2,"taxableItems":[{"taxType":"T1","amount":4.2,"subType":"V009","rate":14}]}],"totalSales":30,"totalCommercialDiscount":0,"totalItemsDiscount":0,"netAmount":30,"feesAmount":0,"totalAmount":34.2,"taxTotals":[{"taxType":"T1","amount":4.2}],"paymentMethod":"C","adjustment":0}`
	if got := string(build(t, input(line("3", "11.40", vat14()))).Body); got != want {
		t.Error(got)
	}
}

func TestContractor(t *testing.T) {
	in := input(line("3", "11.40", vat14()))
	for _, amount := range []string{"0", "0.00001", "11.11111", "34.19999", "34.2"} {
		in.Contractor = &receipt.ContractorShare{Name: "Insurer", Amount: amt(amount)}
		b := build(t, in)
		c, ben := b.Doc.Contractor, b.Doc.Beneficiary
		if c.Amount.Add(ben.Amount) != b.Total || b.Doc.PaymentMethod != "CC" {
			t.Errorf("%s: %s + %s, total %s, %s", amount, c.Amount, ben.Amount, b.Total, b.Doc.PaymentMethod)
		}
		suffix := `"paymentMethod":"CC","adjustment":0,"contractor":{"name":"Insurer","amount":` + amt(amount).String() +
			`},"beneficiary":{"amount":` + b.Total.Sub(amt(amount)).String() + `}}`
		if !bytes.HasSuffix(b.Body, []byte(suffix)) {
			t.Errorf("%s", b.Body)
		}
		// The uuid covers the new members.
		again, err := receipt.UUID(b.Doc, receipt.Quirks{})
		if err != nil || again != b.UUID || !json.Valid(b.Body) {
			t.Error(err)
		}
	}
	// With a discount on the whole receipt, the shares follow the total.
	in.ExtraDiscounts = []receipt.Discount{{Rate: amt("10"), Description: "d"}}
	in.Contractor = &receipt.ContractorShare{Amount: amt("20"), Rate: amt("65"), BeneficiaryRate: amt("35")}
	in.PaymentMethod = "VC"
	b := build(t, in)
	if b.Doc.Contractor.Amount.Add(b.Doc.Beneficiary.Amount) != b.Total || b.Doc.PaymentMethod != "VC" ||
		!bytes.Contains(b.Body, []byte(`"contractor":{"amount":20,"rate":65},"beneficiary":{"amount":`)) ||
		!bytes.HasSuffix(b.Body, []byte(`"rate":35}}`)) {
		t.Errorf("%s", b.Body)
	}
}

func TestContractorValidation(t *testing.T) {
	long := func(n int) string { return strings.Repeat("م", n) }
	for name, c := range map[string]struct {
		share       receipt.ContractorShare
		field, code string
	}{
		"above total": {receipt.ContractorShare{Amount: amt("34.20001")}, "contractor.amount", "out_of_range"},
		"negative":    {receipt.ContractorShare{Amount: amt("-1")}, "contractor.amount", "negative"},
		"rate":        {receipt.ContractorShare{Rate: amt("101")}, "contractor.rate", "out_of_range"},
		"other rate":  {receipt.ContractorShare{BeneficiaryRate: amt("-1")}, "beneficiary.rate", "negative"},
		"long name":   {receipt.ContractorShare{Name: long(101)}, "contractor.name", "out_of_range"},
	} {
		in := input(line("3", "11.40", vat14()))
		in.Contractor = &c.share
		if got := fields(t, in); got[c.field] != c.code || len(got) != 1 {
			t.Errorf("%s: %v", name, got)
		}
	}
	in := input(line("3", "11.40", vat14()))
	in.Contractor = &receipt.ContractorShare{Name: long(100)}
	build(t, in)
	in.Kind, in.ReferenceUUID = receipt.Return, strings.Repeat("a", 64)
	in.Contractor.Name = long(200)
	build(t, in)
	in.Contractor.Name = long(201)
	if got := fields(t, in); got["contractor.name"] != "out_of_range" {
		t.Error(got)
	}
}

func TestBuyerThreshold(t *testing.T) {
	in := input(line("1", "25000", exempt()))
	if got := fields(t, in); got["buyer.id"] != receipt.CodeBuyerRequired || got["buyer.name"] != receipt.CodeBuyerRequired {
		t.Error(got)
	}
	in.Lines[0].UnitPrice = amt("24999.99999")
	build(t, in)
	// The figure of the receipt v1.2 SDK page.
	in.BuyerIDThreshold = amt("150000")
	in.Lines[0].UnitPrice = amt("149999.99999")
	build(t, in)
	in.Lines[0].UnitPrice = amt("150000")
	if got := fields(t, in); got["buyer.id"] != receipt.CodeBuyerRequired || got["buyer.name"] != receipt.CodeBuyerRequired {
		t.Error(got)
	}
	in = input(line("1", "200000", exempt()))
	in.NoBuyerIDCheck = true
	build(t, in)
	in.BuyerIDThreshold = amt("-1")
	if got := fields(t, in); got["buyerIDThreshold"] != receipt.CodeNegative {
		t.Error(got)
	}
}

func TestBatch(t *testing.T) {
	a, b := build(t, input(line("1", "10", vat14()))).Body, build(t, input(line("2", "10", vat14()))).Body
	for q, end := range map[receipt.Quirks]string{{}: `],"signatures":[]}`, {OmitSignatures: true}: `]}`} {
		got, err := receipt.Batch([][]byte{a, b}, q)
		if want := `{"receipts":[` + string(a) + "," + string(b) + end; err != nil || string(got) != want {
			t.Errorf("%s %v", got, err)
		}
	}
	for name, bodies := range map[string][][]byte{
		"none": nil, "bad": {[]byte("{")}, "too many": make([][]byte, receipt.MaxReceiptsPerSubmission+1),
		"too large": {[]byte(`"` + strings.Repeat("a", receipt.MaxSubmissionBytes) + `"`)},
	} {
		if _, err := receipt.Batch(bodies, receipt.Quirks{}); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestDeadlines(t *testing.T) {
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	if receipt.SubmitDeadline(at) != at.Add(24*time.Hour) || receipt.CorrectionDeadline(at, false) != at.Add(72*time.Hour) ||
		receipt.CorrectionDeadline(at, true) != at.Add(96*time.Hour) {
		t.Error("wrong deadline")
	}
}

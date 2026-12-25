package invoice

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/internal/taxcalc"
)

// Codes of the eta.FieldErrors returned by Build and ValidateIssuer.
const (
	CodeRequired       = taxcalc.CodeRequired
	CodeInvalid        = taxcalc.CodeInvalid
	CodeNotPositive    = "not_positive"
	CodeNegative       = taxcalc.CodeNegative
	CodeOutOfRange     = taxcalc.CodeOutOfRange
	CodeOverflow       = taxcalc.CodeOverflow
	CodeUnsupported    = taxcalc.CodeUnsupported
	CodeSameAsIssuer   = "same_as_issuer"
	CodeBookedMismatch = taxcalc.CodeBookedMismatch
	CodeNotAllowed     = taxcalc.CodeNotAllowed
	CodeDuplicate      = taxcalc.CodeDuplicate
)

// Input is what an application knows about a document. Money is in Currency
// unless stated otherwise.
type Input struct {
	// Type is TypeInvoice, TypeCreditNote, TypeDebitNote or an export type.
	// An export has a foreign receiver (type F, with id, name and an address
	// outside EG), an issuer in EG, weights on every line and a
	// ServiceDeliveryDate.
	Type         string
	Version      string // "" means Version10
	IssuedAt     time.Time
	ActivityCode string
	InternalID   string
	// ServiceDeliveryDate is the day, as yyyy-MM-dd in Cairo time, the goods
	// or service were or will be delivered. Required on exports. An export note
	// repeats that of the invoice it refers to.
	ServiceDeliveryDate string
	// Payment and Delivery are optional; an empty one is left out.
	Payment  *Payment
	Delivery *Delivery
	// Issuer needs a branch ID. Receiver.Address.BranchID is not sent.
	Issuer, Receiver Party
	// References are the ETA UUIDs a credit or debit note refers to.
	References             []string
	PurchaseOrderReference string
	SalesOrderReference    string
	Currency               string     // "" means EGP
	ExchangeRate           eta.Amount // EGP per unit of a foreign Currency
	Lines                  []LineInput
	// ExtraDiscount is ETA's extraDiscountAmount: it comes off the total after
	// tax, so it does not reduce any tax. For a discount that should, give each
	// line its share of it, before tax, as LineInput.DiscountAmount.
	ExtraDiscount eta.Amount
	// PersonIDThreshold is the total in EGP from which a person (receiver type
	// P) needs an ID and a name. Zero means PersonIDThresholdEGP.
	PersonIDThreshold eta.Amount
	// NoPersonIDCheck turns that requirement off.
	NoPersonIDCheck bool
}

// PersonIDThresholdEGP is the total from which, equal or above, ETA wants a
// person identified: 25,000 EGP for documents issued from 1 August 2024,
// according to ETA's news of that time.
const PersonIDThresholdEGP = 25000

// LineInput is one line.
type LineInput struct {
	Description  string
	ItemType     string // GS1 or EGS
	ItemCode     string
	UnitType     string
	InternalCode string
	// WeightUnitType (a unit code, e.g. KGM) and WeightQuantity are required on
	// export lines and refused on domestic ones.
	WeightUnitType string
	WeightQuantity eta.Amount
	Quantity       eta.Amount
	UnitPrice      eta.Amount
	DiscountRate   eta.Amount // percent
	// DiscountAmount, when set, is the line's discount before tax in the
	// document currency, for amounts a rate cannot express. It excludes a
	// DiscountRate and is at most Quantity times UnitPrice.
	DiscountAmount *eta.Amount
	Taxes          []TaxInput
	// NoTax allows a line without taxes, for issuers not registered for VAT.
	NoTax bool
	// ValueDifference may be negative; it enters the T1 and T2 bases.
	ValueDifference eta.Amount
	// ItemsDiscount is a discount after tax, taken off the line total.
	ItemsDiscount eta.Amount
	// Net, when set, is the booked net of an EGP line and wins over the
	// computed one. It must be within 0.01 of it.
	Net *eta.Amount
}

// TaxInput is one tax on a line. T1, T2 and T4 are computed from Rate. T3 and
// the fees T5 to T20 take their amount from Fixed, since ETA states no formula
// for them; a fee's Rate is sent as given.
type TaxInput struct {
	Type    string     // T1 to T20
	SubType string     // e.g. V009
	Rate    eta.Amount // percent
	Fixed   eta.Amount // in the document currency
	// Amount, when set, is the booked tax of an EGP line and wins over the
	// computed or declared one. It must be within 0.01 of it.
	Amount *eta.Amount
}

var (
	one     = eta.AmountFromInt(1)
	hundred = eta.AmountFromInt(100)
)

type checker struct{ errs eta.FieldErrors }

func (c *checker) add(field, code, msg string) {
	c.errs = append(c.errs, eta.FieldError{Field: field, Code: code, Message: msg})
}

func (c *checker) required(field, v string) {
	if strings.TrimSpace(v) == "" {
		c.add(field, CodeRequired, "required")
	}
}

// nonNegative reports whether a is a usable amount of zero or more.
func (c *checker) nonNegative(field string, a eta.Amount) bool {
	switch {
	case !a.Valid():
		c.add(field, CodeOverflow, "the number is out of range")
	case a.Sign() < 0:
		c.add(field, CodeNegative, "must not be negative")
	default:
		return true
	}
	return false
}

// letters reports whether s is n letters from A to Z, as ISO codes are.
func letters(s string, n int) bool {
	return len(s) == n && strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == ""
}

func (c *checker) address(field string, a PartyAddress) {
	if !letters(a.Country, 2) {
		c.add(field+".country", CodeInvalid, "use a two-letter ISO country code")
	}
	c.required(field+".governate", a.Governate)
	c.required(field+".regionCity", a.RegionCity)
	c.required(field+".street", a.Street)
	c.required(field+".buildingNumber", a.BuildingNumber)
}

func digitsOnly(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func (c *checker) issuer(p Party, activityCode string) {
	c.required("activityCode", activityCode)
	if p.Type != "B" {
		c.add("issuer.type", CodeInvalid, "the issuer must be a business (B)")
	}
	c.required("issuer.id", p.ID)
	c.required("issuer.name", p.Name)
	c.required("issuer.address.branchID", p.Address.BranchID)
	c.address("issuer.address", p.Address)
}

// ValidateIssuer checks the issuer settings Build needs, so an application can
// find configuration problems before a queue run. It returns eta.FieldErrors
// or nil; do not pass these on from queue.Runner.Prepare.
func ValidateIssuer(issuer Party, activityCode string) error {
	c := &checker{}
	issuer.Address.Country = strings.ToUpper(issuer.Address.Country) // as Build does
	c.issuer(issuer, activityCode)
	if len(c.errs) > 0 {
		return c.errs
	}
	return nil
}

func (c *checker) receiver(issuer, receiver Party) {
	switch receiver.Type {
	case "B", "F":
		c.required("receiver.id", receiver.ID)
		c.required("receiver.name", receiver.Name)
		c.address("receiver.address", receiver.Address)
	case "P":
		// Identification depends on the total: Input.PersonIDThreshold.
	default:
		c.add("receiver.type", CodeInvalid, "must be B, P or F")
	}
	if receiver.Type == "B" && receiver.ID != "" {
		switch {
		case receiver.ID == issuer.ID:
			c.add("receiver.id", CodeSameAsIssuer, "receiver and issuer cannot be the same")
		case !digitsOnly(receiver.ID):
			c.add("receiver.id", CodeInvalid, "must contain digits only")
		}
	}
}

// export checks what only export documents require.
func (c *checker) export(issuer, receiver Party) {
	if issuer.Address.Country != "EG" {
		c.add("issuer.address.country", CodeInvalid, "the issuer of an export is in EG")
	}
	if receiver.Type != "F" {
		c.add("receiver.type", CodeInvalid, "the receiver of an export is a foreigner (F)")
		return
	}
	if receiver.Address.Country == "EG" {
		c.add("receiver.address.country", CodeInvalid, "the receiver of an export is outside EG")
	}
}

// delivery returns a copy of d to send, or nil when there is nothing in it.
func (c *checker) delivery(d *Delivery) *Delivery {
	if d == nil || *d == (Delivery{}) {
		return nil
	}
	out := *d
	out.CountryOfOrigin = strings.ToUpper(out.CountryOfOrigin)
	if out.CountryOfOrigin != "" && !letters(out.CountryOfOrigin, 2) {
		c.add("delivery.countryOfOrigin", CodeInvalid, "use a two-letter ISO country code")
	}
	weight := func(field string, w *eta.Amount) *eta.Amount {
		if w == nil {
			return nil
		}
		c.nonNegative(field, *w)
		v := *w
		return &v
	}
	out.GrossWeight = weight("delivery.grossWeight", d.GrossWeight)
	out.NetWeight = weight("delivery.netWeight", d.NetWeight)
	return &out
}

// Build makes an unsigned document. All amounts in it are EGP, rounded to 5
// decimals half away from zero. It returns every problem found as
// eta.FieldErrors. IssuedAt is used as given (in UTC, to the second); ETA
// refuses times in the future, so allow for clock skew.
func Build(in Input) (*Document, error) {
	c := &checker{}
	export := slices.Contains([]string{TypeExportInvoice, TypeExportCreditNote, TypeExportDebitNote}, in.Type)
	note := slices.Contains([]string{TypeCreditNote, TypeDebitNote, TypeExportCreditNote, TypeExportDebitNote}, in.Type)
	if !export && !slices.Contains([]string{TypeInvoice, TypeCreditNote, TypeDebitNote}, in.Type) {
		c.add("type", CodeInvalid, "must be I, C, D, ei, ec or ed")
	}
	version := in.Version
	if version == "" {
		version = Version10
	}
	if version != Version10 && version != Version09 {
		c.add("version", CodeInvalid, "must be 1.0 or 0.9")
	}
	if in.IssuedAt.IsZero() {
		c.add("issuedAt", CodeRequired, "required")
	}
	c.required("internalID", in.InternalID)

	issuer, receiver := in.Issuer, in.Receiver
	issuer.Address.Country = strings.ToUpper(issuer.Address.Country)
	receiver.Address.Country = strings.ToUpper(receiver.Address.Country)
	receiver.Address.BranchID = ""
	issuer.ID, receiver.ID = strings.TrimSpace(issuer.ID), strings.TrimSpace(receiver.ID)
	c.issuer(issuer, in.ActivityCode)
	c.receiver(issuer, receiver)
	if export {
		c.export(issuer, receiver)
		c.required("serviceDeliveryDate", in.ServiceDeliveryDate)
	}
	if in.ServiceDeliveryDate != "" {
		if _, err := time.Parse(time.DateOnly, in.ServiceDeliveryDate); err != nil {
			c.add("serviceDeliveryDate", CodeInvalid, "use yyyy-MM-dd")
		}
	}

	doc := &Document{
		Issuer: issuer, Receiver: receiver,
		DocumentType: in.Type, DocumentTypeVersion: version,
		DateTimeIssued:       in.IssuedAt.UTC().Format("2006-01-02T15:04:05Z"),
		TaxpayerActivityCode: in.ActivityCode, InternalID: in.InternalID,
		PurchaseOrderReference: in.PurchaseOrderReference, SalesOrderReference: in.SalesOrderReference,
		ServiceDeliveryDate: in.ServiceDeliveryDate, Delivery: c.delivery(in.Delivery),
		TaxTotals: []TaxTotal{},
	}
	if in.Payment != nil && *in.Payment != (Payment{}) {
		payment := *in.Payment
		doc.Payment = &payment
	}
	if note {
		doc.References = slices.Clone(in.References)
		if len(in.References) == 0 || slices.Contains(in.References, "") {
			c.add("references", CodeRequired, "the original document must be accepted by ETA first")
		}
	} else if len(in.References) > 0 {
		c.add("references", CodeNotAllowed, "only credit and debit notes refer to documents")
	}

	currency := strings.ToUpper(strings.TrimSpace(in.Currency))
	if currency == "" {
		currency = "EGP"
	}
	if !letters(currency, 3) {
		c.add("currency", CodeInvalid, "use a three-letter ISO currency code")
	}
	foreign := currency != "EGP"
	rate := one
	switch {
	case foreign:
		rate = in.ExchangeRate
		if !rate.Valid() || rate.Sign() <= 0 {
			c.add("exchangeRate", CodeNotPositive, "must be greater than zero")
		}
	case !in.ExchangeRate.IsZero() && in.ExchangeRate != one:
		c.add("exchangeRate", CodeNotAllowed, "EGP documents have no exchange rate")
	}

	if len(in.Lines) == 0 {
		c.add("lines", CodeRequired, "add at least one line")
	}
	taxTotals := map[string]eta.Amount{}
	var sumSales, sumDisc, sumNet, sumItems, sumTotal eta.Amount
	for i, l := range in.Lines {
		key := fmt.Sprintf("lines[%d]", i)
		desc := strings.TrimSpace(l.Description)
		c.required(key+".description", desc)
		if l.ItemType != "GS1" && l.ItemType != "EGS" {
			c.add(key+".itemType", CodeInvalid, "must be GS1 or EGS")
		}
		c.required(key+".itemCode", l.ItemCode)
		c.required(key+".unitType", l.UnitType)
		switch {
		case export:
			c.required(key+".weightUnitType", l.WeightUnitType)
			if !l.WeightQuantity.Valid() || l.WeightQuantity.Sign() <= 0 {
				c.add(key+".weightQuantity", CodeNotPositive, "must be greater than zero")
			}
		case l.WeightUnitType != "" || !l.WeightQuantity.IsZero():
			c.add(key+".weightUnitType", CodeNotAllowed, "only export lines have weights")
		}
		if !l.Quantity.Valid() || l.Quantity.Sign() <= 0 {
			c.add(key+".quantity", CodeNotPositive, "must be greater than zero")
		}
		c.nonNegative(key+".unitPrice", l.UnitPrice)
		if c.nonNegative(key+".discountRate", l.DiscountRate) && l.DiscountRate.Cmp(hundred) > 0 {
			c.add(key+".discountRate", CodeOutOfRange, "must be at most 100")
		}

		discounted := l.DiscountRate.Sign() > 0
		var amount eta.Amount // DiscountAmount, once checked
		if l.DiscountAmount != nil {
			field := key + ".discountAmount"
			switch {
			case !l.DiscountRate.IsZero():
				c.add(field, CodeNotAllowed, "set a discount rate or an amount, not both")
			case !c.nonNegative(field, *l.DiscountAmount):
			case l.DiscountAmount.Cmp(l.Quantity.Mul(l.UnitPrice)) > 0:
				c.add(field, CodeOutOfRange, "must not exceed quantity times unit price")
			default:
				amount = *l.DiscountAmount
				discounted = amount.Sign() > 0
			}
		}

		price := l.UnitPrice
		if foreign {
			price = l.UnitPrice.Mul(rate)
		}
		sales := l.Quantity.Mul(price)
		disc := sales.Percent(l.DiscountRate)
		if l.DiscountAmount != nil {
			disc = amount
			if foreign {
				disc = amount.Mul(rate)
			}
			// Converting and rounding must not put the discount above the sales.
			if disc.Cmp(sales) > 0 {
				disc = sales
			}
		}
		net := sales.Sub(disc)
		if l.Net != nil {
			// The discount absorbs the booked rounding. Without a discount,
			// or when rounding put the net above quantity x price, the sales
			// total is the net itself: a discount is never negative.
			net = taxcalc.Booked(l.Net, net, foreign, func(code, msg string) { c.add(key+".net", code, msg) })
			if !foreign {
				disc = sales.Sub(net)
				if !discounted || disc.Sign() < 0 {
					sales, disc = net, eta.Amount{}
				}
			}
		}
		convert := func(a eta.Amount) eta.Amount {
			if foreign {
				return a.Mul(rate)
			}
			return a
		}
		if !l.ValueDifference.Valid() {
			c.add(key+".valueDifference", CodeOverflow, "the number is out of range")
		}
		c.nonNegative(key+".itemsDiscount", l.ItemsDiscount)
		switch {
		case len(l.Taxes) == 0 && !l.NoTax:
			c.add(key+".taxes", CodeRequired, "every line needs a tax, or NoTax for an issuer not registered for VAT")
		case len(l.Taxes) > 0 && l.NoTax:
			c.add(key+".taxes", CodeNotAllowed, "a NoTax line has no taxes")
		}
		calc := taxcalc.Line{Net: net, ValueDifference: convert(l.ValueDifference), ItemsDiscount: convert(l.ItemsDiscount),
			T2IncludesT3: true, Foreign: foreign}
		for _, t := range l.Taxes {
			calc.Taxes = append(calc.Taxes, taxcalc.Tax{Type: t.Type, SubType: t.SubType, Rate: t.Rate,
				Fixed: convert(t.Fixed), Booked: t.Amount})
		}
		res := taxcalc.Compute(key, calc, c.add)

		line := Line{
			Description: desc, ItemType: l.ItemType, ItemCode: l.ItemCode, UnitType: l.UnitType,
			Quantity: l.Quantity, InternalCode: l.InternalCode,
			SalesTotal: sales, NetTotal: net, Total: res.Total,
			ValueDifference: calc.ValueDifference, ItemsDiscount: calc.ItemsDiscount, TotalTaxableFees: res.Fees,
			UnitValue:    UnitValue{CurrencySold: currency, AmountEGP: price},
			TaxableItems: []TaxableItem{},
		}
		if export {
			w := l.WeightQuantity
			line.WeightUnitType, line.WeightQuantity = l.WeightUnitType, &w
		}
		if foreign {
			sold, r := l.UnitPrice, rate
			line.UnitValue.AmountSold, line.UnitValue.CurrencyExchangeRate = &sold, &r
		}
		if !disc.IsZero() || l.DiscountRate.Sign() > 0 {
			line.Discount = &Discount{Rate: l.DiscountRate, Amount: disc}
		}
		for j, t := range l.Taxes {
			tax := res.Amounts[j]
			line.TaxableItems = append(line.TaxableItems, TaxableItem{TaxType: t.Type, Amount: tax, SubType: t.SubType, Rate: t.Rate})
			taxTotals[t.Type] = taxTotals[t.Type].Add(tax)
		}
		if !sales.Valid() || !net.Valid() || !res.Total.Valid() || !price.Valid() {
			c.add(key, CodeOverflow, "the line's amounts are out of range")
		}
		doc.InvoiceLines = append(doc.InvoiceLines, line)
		sumSales, sumDisc = sumSales.Add(sales), sumDisc.Add(disc)
		sumNet, sumTotal = sumNet.Add(net), sumTotal.Add(res.Total)
		sumItems = sumItems.Add(calc.ItemsDiscount)
	}

	extra := in.ExtraDiscount
	if c.nonNegative("extraDiscount", extra) && foreign {
		extra = extra.Mul(rate)
	}
	doc.TotalSalesAmount, doc.TotalDiscountAmount, doc.NetAmount = sumSales, sumDisc, sumNet
	doc.ExtraDiscountAmount, doc.TotalItemsDiscountAmount = extra, sumItems
	doc.TotalAmount = sumTotal.Sub(extra)
	types := make([]string, 0, len(taxTotals))
	for t := range taxTotals {
		types = append(types, t)
	}
	slices.SortFunc(types, func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b)) })
	for _, t := range types {
		doc.TaxTotals = append(doc.TaxTotals, TaxTotal{TaxType: t, Amount: taxTotals[t]})
		if !taxTotals[t].Valid() {
			c.add("taxTotals", CodeOverflow, "the tax total is out of range")
		}
	}
	switch {
	case !sumSales.Valid() || !sumDisc.Valid() || !sumNet.Valid() || !doc.TotalAmount.Valid():
		c.add("totalAmount", CodeOverflow, "the totals are out of range")
	case doc.TotalAmount.Sign() < 0:
		c.add("extraDiscount", CodeOutOfRange, "must not exceed the total")
	}
	threshold := in.PersonIDThreshold
	if threshold.IsZero() {
		threshold = eta.AmountFromInt(PersonIDThresholdEGP)
	}
	switch {
	case !threshold.Valid() || threshold.Sign() < 0:
		c.add("personIDThreshold", CodeNegative, "must not be negative; set NoPersonIDCheck to turn the check off")
	case !in.NoPersonIDCheck && receiver.Type == "P" && doc.TotalAmount.Valid() && doc.TotalAmount.Cmp(threshold) >= 0:
		c.required("receiver.id", receiver.ID)
		c.required("receiver.name", receiver.Name)
	}
	if len(c.errs) > 0 {
		return nil, c.errs
	}
	return doc, nil
}

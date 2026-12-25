package receipt

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/internal/taxcalc"
)

// Codes of the eta.FieldErrors returned by Build.
const (
	CodeRequired     = taxcalc.CodeRequired
	CodeInvalid      = taxcalc.CodeInvalid
	CodeNotPositive  = "not_positive"
	CodeNegative     = taxcalc.CodeNegative
	CodeOutOfRange   = taxcalc.CodeOutOfRange
	CodeOverflow     = taxcalc.CodeOverflow
	CodeUnsupported  = taxcalc.CodeUnsupported
	CodeSameAsSeller = "same_as_seller"
	CodeNotAllowed   = taxcalc.CodeNotAllowed
	CodeDuplicate    = taxcalc.CodeDuplicate
	// CodeBuyerRequired: the total needs an identified buyer. Refuse the sale
	// or collect the national ID and name.
	CodeBuyerRequired = "buyer_required"
)

// The default payment methods: without and with a contractor.
const (
	PaymentCash           = "C"
	PaymentCashContractor = "CC"
)

const paymentMethods = "C V CC VC VO PR GC P O"

// Input is what an application knows about a receipt. Amounts are in Currency.
type Input struct {
	Kind     Kind
	Number   string
	IssuedAt time.Time
	// PreviousUUID is the point of sale's previous receipt, "" for its first.
	PreviousUUID string
	// ReferenceUUID is the sale being returned: required for Return, optional
	// for ReturnWithoutReference.
	ReferenceUUID string
	// ReferenceOldUUID is the invalid receipt this one corrects.
	ReferenceOldUUID string
	// DocumentUseReason (I or B) and SalesIssuedAt are required for
	// ReturnWithoutReference.
	DocumentUseReason string
	SalesIssuedAt     time.Time

	Currency     string     // "" means EGP
	ExchangeRate eta.Amount // EGP per unit of a foreign Currency

	Seller         Seller
	Buyer          Buyer
	Lines          []Line
	ExtraDiscounts []Discount // rates apply to the net amount
	// PaymentMethod "" means cash (C), or cash with contractor (CC) when
	// there is a Contractor.
	PaymentMethod string
	// Contractor, for an insured or otherwise shared sale, pays part of the
	// total; the buyer (the beneficiary) pays the rest.
	Contractor *ContractorShare
	// BuyerIDThreshold is the total in EGP from which a person must be
	// identified. Zero means BuyerIDThresholdEGP (25,000, the figure in ETA's
	// August 2024 notice, which may or may not cover receipts). The receipt
	// v1.2 SDK page says 150,000: set that to follow the page.
	BuyerIDThreshold eta.Amount
	// NoBuyerIDCheck turns that requirement off.
	NoBuyerIDCheck bool

	SalesOrderCode string
	DeliveryMode   string
	GrossWeight    eta.Amount // 0 leaves it out
	NetWeight      eta.Amount

	Quirks Quirks
}

// ContractorShare is what a contractor, such as an insurer, pays of a receipt.
// The beneficiary's amount is the total less Amount, so the two always add up.
//
// Never put a patient, doctor or diagnosis in any field of a receipt.
type ContractorShare struct {
	Name   string     // optional; at most 100 characters on a sale, 200 on a return
	Amount eta.Amount // 0 to the total, in the receipt's currency
	// Rate and BeneficiaryRate are sent only when not zero. The SDK does not
	// say whether they are percentages or fractions, so none is computed.
	Rate            eta.Amount
	BeneficiaryRate eta.Amount
}

// Line is one line of an Input.
type Line struct {
	InternalCode string
	Description  string
	ItemType     string // GS1 or EGS
	ItemCode     string
	UnitType     string
	Quantity     eta.Amount
	UnitPrice    eta.Amount
	// TaxInclusive says UnitPrice includes VAT. It needs exactly one T1 tax:
	// the unit price sent is UnitPrice / (1 + rate), rounded to 5 decimals.
	TaxInclusive bool
	// Commercial discounts come off before tax, item discounts after it.
	Discounts              []Discount
	ItemDiscounts          []Discount
	AdditionalDiscount     *Discount // on what Discounts leave
	AdditionalItemDiscount *Discount // on net sale less ItemDiscounts
	ValueDifference        eta.Amount
	Taxes                  []Tax
	// NoTax allows a line without taxes, for sellers not registered for VAT.
	// An exempt item is a zero-rate T1 tax, not NoTax.
	NoTax bool
}

// Tax is one tax on a line. T1, T2 and T4 are computed from Rate. T3 and the
// fees T5 to T20 take their amount from Fixed, since ETA states no formula for
// them.
type Tax struct {
	Type    string     // T1 to T20
	SubType string     // e.g. V009
	Rate    eta.Amount // percent
	Fixed   eta.Amount
}

// Built is a receipt ready to store and send.
type Built struct {
	Doc   *Document
	UUID  string
	Body  []byte     // the exact JSON to submit
	Total eta.Amount // totalAmount, in the receipt's currency
}

var hundred = eta.AmountFromInt(100)

type builder struct {
	errs   eta.FieldErrors
	quirks Quirks
}

func (b *builder) add(field, code, msg string) {
	b.errs = append(b.errs, eta.FieldError{Field: field, Code: code, Message: msg})
}

// clean makes s safe to hash, unless Quirks keep it as it is.
func (b *builder) clean(s string) string {
	s = strings.ToValidUTF8(s, " ")
	if !b.quirks.KeepSpecialCharacters {
		s = strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f || r == '"' || r == '\\' || r == 0x2028 || r == 0x2029 {
				return ' '
			}
			return r
		}, s)
	}
	return s
}

// text cleans a mandatory string, reporting it when blank or too long.
func (b *builder) text(field, s string, limit int) string {
	s = b.clean(s)
	switch {
	case strings.TrimSpace(s) == "":
		b.add(field, CodeRequired, "required")
	case limit > 0 && len([]rune(s)) > limit:
		b.add(field, CodeOutOfRange, fmt.Sprintf("at most %d characters", limit))
	}
	return s
}

func (b *builder) nonNegative(field string, a eta.Amount) bool {
	switch {
	case !a.Valid():
		b.add(field, CodeOverflow, "the number is out of range")
	case a.Sign() < 0:
		b.add(field, CodeNegative, "must not be negative")
	default:
		return true
	}
	return false
}

func (b *builder) uuidRef(field, s string) {
	ok := len(s) == 64
	for _, r := range s {
		ok = ok && (r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	}
	if s != "" && !ok {
		b.add(field, CodeInvalid, "a receipt uuid has 64 characters")
	}
}

// letters reports whether s is n letters from A to Z, as ISO codes are.
func letters(s string, n int) bool {
	return len(s) == n && strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == ""
}

func digits(s string, n int) bool {
	return len(s) == n && strings.Trim(s, "0123456789") == ""
}

// discount completes one discount against its base and returns it with the
// amount.
func (b *builder) discount(field string, d Discount, base eta.Amount) Discount {
	d.Description = b.text(field+".description", d.Description, 50)
	if b.nonNegative(field+".rate", d.Rate) && d.Rate.Cmp(hundred) > 0 {
		b.add(field+".rate", CodeOutOfRange, "must be at most 100")
	}
	if d.Rate.Sign() > 0 {
		d.Amount = base.Percent(d.Rate)
	}
	b.nonNegative(field+".amount", d.Amount)
	return d
}

// discounts completes a list of discounts and an additional one, which applies
// to what the list leaves of base.
func (b *builder) discounts(field, addField string, list []Discount, extra *Discount, base eta.Amount) (out []Discount, add *Discount, sum eta.Amount) {
	for i, d := range list {
		d = b.discount(fmt.Sprintf("%s[%d]", field, i), d, base)
		out, sum = append(out, d), sum.Add(d.Amount)
	}
	if extra != nil {
		d := b.discount(addField, *extra, base.Sub(sum))
		add, sum = &d, sum.Add(d.Amount)
	}
	return out, add, sum
}

type totals struct {
	sales, commercial, items, net, lines eta.Amount
	taxes                                map[string]eta.Amount
}

func (b *builder) line(i int, l Line, t *totals) Item {
	key := fmt.Sprintf("lines[%d]", i)
	item := Item{
		InternalCode: b.text(key+".internalCode", l.InternalCode, 50),
		Description:  b.text(key+".description", l.Description, 500),
		ItemType:     l.ItemType,
		ItemCode:     b.text(key+".itemCode", l.ItemCode, 100),
		UnitType:     b.text(key+".unitType", l.UnitType, 30),
		Quantity:     l.Quantity,
	}
	if l.ItemType != "GS1" && l.ItemType != "EGS" {
		b.add(key+".itemType", CodeInvalid, "must be GS1 or EGS")
	}
	if !l.Quantity.Valid() || l.Quantity.Sign() <= 0 {
		b.add(key+".quantity", CodeNotPositive, "must be greater than zero")
	}
	b.nonNegative(key+".unitPrice", l.UnitPrice)

	switch {
	case len(l.Taxes) == 0 && !l.NoTax:
		b.add(key+".taxes", CodeRequired, "every line needs a tax, or NoTax for a seller not registered for VAT")
	case len(l.Taxes) > 0 && l.NoTax:
		b.add(key+".taxes", CodeNotAllowed, "a NoTax line has no taxes")
	}
	price := l.UnitPrice
	if l.TaxInclusive {
		switch {
		case len(l.Taxes) == 1 && l.Taxes[0].Type == "T1":
			price = price.Mul(hundred).Div(hundred.Add(l.Taxes[0].Rate))
		case len(l.Taxes) > 0:
			b.add(key+".taxInclusive", CodeUnsupported, "a tax-inclusive price needs exactly one T1 tax")
		}
	}
	item.UnitPrice = price
	item.TotalSale = l.Quantity.Mul(price)

	var commercial, itemDisc eta.Amount
	item.CommercialDiscountData, item.AdditionalCommercialDiscount, commercial =
		b.discounts(key+".discounts", key+".additionalDiscount", l.Discounts, l.AdditionalDiscount, item.TotalSale)
	item.NetSale = item.TotalSale.Sub(commercial)
	if item.NetSale.Valid() && item.NetSale.Sign() < 0 {
		b.add(key+".discounts", CodeOutOfRange, "the discounts exceed the line")
	}
	item.ItemDiscountData, item.AdditionalItemDiscount, itemDisc =
		b.discounts(key+".itemDiscounts", key+".additionalItemDiscount", l.ItemDiscounts, l.AdditionalItemDiscount, item.NetSale)

	if !l.ValueDifference.Valid() {
		b.add(key+".valueDifference", CodeOverflow, "the number is out of range")
	} else if !l.ValueDifference.IsZero() {
		v := l.ValueDifference
		item.ValueDifference = &v
	}
	calc := taxcalc.Line{Net: item.NetSale, ValueDifference: l.ValueDifference, ItemsDiscount: itemDisc}
	for _, x := range l.Taxes {
		subType := b.clean(x.SubType)
		if strings.TrimSpace(subType) == "" {
			subType = "" // reported as required
		}
		calc.Taxes = append(calc.Taxes, taxcalc.Tax{Type: x.Type, SubType: subType, Rate: x.Rate, Fixed: x.Fixed})
	}
	res := taxcalc.Compute(key, calc, b.add)
	item.Total = res.Total
	for j, x := range l.Taxes {
		amount := res.Amounts[j]
		t.taxes[x.Type] = t.taxes[x.Type].Add(amount)
		if b.quirks.OmitExemptTaxItem && x.Type == "T1" && x.Rate.IsZero() && amount.IsZero() {
			continue
		}
		item.TaxableItems = append(item.TaxableItems, TaxableItem{TaxType: x.Type, Amount: amount, SubType: calc.Taxes[j].SubType, Rate: x.Rate})
	}
	if !item.TotalSale.Valid() || !item.NetSale.Valid() || !item.Total.Valid() || !price.Valid() {
		b.add(key, CodeOverflow, "the line's amounts are out of range")
	}
	t.sales, t.net = t.sales.Add(item.TotalSale), t.net.Add(item.NetSale)
	t.commercial, t.items = t.commercial.Add(commercial), t.items.Add(itemDisc)
	t.lines = t.lines.Add(item.Total)
	return item
}

func (b *builder) seller(s Seller) Seller {
	if !digits(s.RIN, 9) {
		b.add("seller.rin", CodeInvalid, "must be 9 digits")
	}
	s.CompanyTradeName = b.text("seller.companyTradeName", s.CompanyTradeName, 200)
	s.BranchCode = b.text("seller.branchCode", s.BranchCode, 50)
	s.DeviceSerialNumber = b.text("seller.deviceSerialNumber", s.DeviceSerialNumber, 100)
	s.ActivityCode = b.text("seller.activityCode", s.ActivityCode, 10)
	s.SyndicateLicenseNumber = b.clean(s.SyndicateLicenseNumber)
	a := &s.BranchAddress
	a.Country = strings.ToUpper(a.Country)
	if !letters(a.Country, 2) {
		b.add("seller.branchAddress.country", CodeInvalid, "use a two-letter ISO country code")
	}
	a.Governate = b.text("seller.branchAddress.governate", a.Governate, 100)
	a.RegionCity = b.text("seller.branchAddress.regionCity", a.RegionCity, 100)
	a.Street = b.text("seller.branchAddress.street", a.Street, 200)
	a.BuildingNumber = b.text("seller.branchAddress.buildingNumber", a.BuildingNumber, 100)
	for _, p := range []*string{&a.PostalCode, &a.Floor, &a.Room, &a.Landmark, &a.AdditionalInformation} {
		*p = b.clean(*p)
	}
	return s
}

// shares splits the total between the contractor and the beneficiary.
func (b *builder) shares(in Input, total eta.Amount) (*Contractor, *Beneficiary) {
	c := in.Contractor
	if c == nil {
		return nil, nil
	}
	name := b.clean(c.Name)
	limit := 100
	if in.Kind != Sale {
		limit = 200
	}
	if len([]rune(name)) > limit {
		b.add("contractor.name", CodeOutOfRange, fmt.Sprintf("at most %d characters", limit))
	}
	if strings.TrimSpace(name) == "" {
		name = ""
	}
	if b.nonNegative("contractor.amount", c.Amount) && total.Valid() && c.Amount.Cmp(total) > 0 {
		b.add("contractor.amount", CodeOutOfRange, "must not exceed the total")
	}
	for _, r := range []struct {
		field string
		rate  eta.Amount
	}{{"contractor.rate", c.Rate}, {"beneficiary.rate", c.BeneficiaryRate}} {
		if b.nonNegative(r.field, r.rate) && r.rate.Cmp(hundred) > 0 {
			b.add(r.field, CodeOutOfRange, "must be at most 100")
		}
	}
	return &Contractor{Name: name, Amount: c.Amount, Rate: c.Rate},
		&Beneficiary{Amount: total.Sub(c.Amount), Rate: c.BeneficiaryRate}
}

// buyer applies the SDK's identification rules to a total in EGP.
func (b *builder) buyer(u Buyer, rin string, totalEGP, threshold eta.Amount) Buyer {
	if u.Type == "" {
		u.Type = "P"
	}
	u.ID, u.Name = strings.TrimSpace(b.clean(u.ID)), b.clean(u.Name)
	u.MobileNumber, u.PaymentNumber = b.clean(u.MobileNumber), b.clean(u.PaymentNumber)
	named := strings.TrimSpace(u.Name) != ""
	switch u.Type {
	case "B":
		switch {
		case u.ID == "":
			b.add("buyer.id", CodeRequired, "a business buyer needs its registration number")
		case u.ID == rin:
			b.add("buyer.id", CodeSameAsSeller, "buyer and seller cannot be the same")
		case !digits(u.ID, 9):
			b.add("buyer.id", CodeInvalid, "must be 9 digits")
		}
		if !named {
			b.add("buyer.name", CodeRequired, "a business buyer needs its name")
		}
	case "P":
		if u.ID != "" && !digits(u.ID, 14) {
			b.add("buyer.id", CodeInvalid, "a national ID has 14 digits")
		}
		if threshold.Sign() > 0 && totalEGP.Cmp(threshold) >= 0 {
			if u.ID == "" {
				b.add("buyer.id", CodeBuyerRequired, "this total needs the buyer's national ID")
			}
			if !named {
				b.add("buyer.name", CodeBuyerRequired, "this total needs the buyer's name")
			}
		}
	case "F":
	default:
		b.add("buyer.type", CodeInvalid, "must be B, P or F")
	}
	return u
}

func (b *builder) header(in Input) (Header, string) {
	const layout = "2006-01-02T15:04:05Z"
	h := Header{
		ReceiptNumber: b.text("number", in.Number, 50),
		PreviousUUID:  in.PreviousUUID, ReferenceUUID: in.ReferenceUUID, ReferenceOldUUID: in.ReferenceOldUUID,
		DocumentUseReason: in.DocumentUseReason,
		SOrderNameCode:    b.clean(in.SalesOrderCode), OrderDeliveryMode: b.clean(in.DeliveryMode),
	}
	if in.IssuedAt.IsZero() {
		b.add("issuedAt", CodeRequired, "required")
	}
	h.DateTimeIssued = in.IssuedAt.UTC().Format(layout)
	if !in.SalesIssuedAt.IsZero() {
		h.SalesIssuedDateTime = in.SalesIssuedAt.UTC().Format(layout)
	}
	b.uuidRef("previousUUID", in.PreviousUUID)
	b.uuidRef("referenceUUID", in.ReferenceUUID)
	b.uuidRef("referenceOldUUID", in.ReferenceOldUUID)

	receiptType := ""
	switch in.Kind {
	case Sale:
		receiptType = "s"
		if in.ReferenceUUID != "" {
			b.add("referenceUUID", CodeNotAllowed, "a sale refers to no receipt")
		}
	case Return:
		receiptType = "r"
		if in.ReferenceUUID == "" {
			b.add("referenceUUID", CodeRequired, "a return names the sale receipt")
		}
	case ReturnWithoutReference:
		receiptType = "RWR"
		if in.DocumentUseReason == "" {
			b.add("documentUseReason", CodeRequired, "required")
		}
		if in.SalesIssuedAt.IsZero() {
			b.add("salesIssuedAt", CodeRequired, "required")
		}
	default:
		b.add("kind", CodeInvalid, "unknown receipt kind")
	}
	if in.Kind == Sale && (in.DocumentUseReason != "" || !in.SalesIssuedAt.IsZero()) {
		b.add("documentUseReason", CodeNotAllowed, "only returns have these")
	}
	if r := in.DocumentUseReason; r != "" && r != "I" && r != "B" {
		b.add("documentUseReason", CodeInvalid, "must be I or B")
	}
	if b.quirks.UpperCaseReceiptType {
		receiptType = strings.ToUpper(receiptType)
	}
	if in.Kind == Return && b.quirks.ReturnType != "" {
		receiptType = b.quirks.ReturnType
	}

	h.Currency = strings.ToUpper(strings.TrimSpace(in.Currency))
	if h.Currency == "" {
		h.Currency = "EGP"
	}
	switch {
	case !letters(h.Currency, 3):
		b.add("currency", CodeInvalid, "use a three-letter ISO currency code")
	case h.Currency != "EGP":
		h.ExchangeRate = in.ExchangeRate
		if !in.ExchangeRate.Valid() || in.ExchangeRate.Sign() <= 0 {
			b.add("exchangeRate", CodeNotPositive, "must be greater than zero")
		}
	case !in.ExchangeRate.IsZero():
		b.add("exchangeRate", CodeNotAllowed, "EGP receipts have no exchange rate")
	}
	weight := func(field string, a eta.Amount) *eta.Amount {
		if !b.nonNegative(field, a) || a.IsZero() {
			return nil
		}
		return &a
	}
	h.GrossWeight, h.NetWeight = weight("grossWeight", in.GrossWeight), weight("netWeight", in.NetWeight)
	return h, receiptType
}

// Build makes a receipt, its uuid and the bytes to send. It returns every
// problem found as eta.FieldErrors. All rounding is to 5 decimals, half away
// from zero. IssuedAt is used in UTC, to the second.
func Build(in Input) (*Built, error) {
	b := &builder{quirks: in.Quirks}
	header, receiptType := b.header(in)
	doc := &Document{
		Header:       header,
		DocumentType: DocumentType{ReceiptType: receiptType, TypeVersion: "1.2"},
		Seller:       b.seller(in.Seller),
	}
	doc.PaymentMethod = in.PaymentMethod
	if doc.PaymentMethod == "" {
		doc.PaymentMethod = PaymentCash
		if in.Contractor != nil {
			doc.PaymentMethod = PaymentCashContractor
		}
	}
	if !slices.Contains(strings.Fields(paymentMethods), doc.PaymentMethod) {
		b.add("paymentMethod", CodeInvalid, "must be one of "+paymentMethods)
	}
	if len(in.Lines) < 1 || len(in.Lines) > MaxLines {
		b.add("lines", CodeOutOfRange, fmt.Sprintf("a receipt has 1 to %d lines", MaxLines))
	}
	t := &totals{taxes: map[string]eta.Amount{}}
	for i, l := range in.Lines[:min(len(in.Lines), MaxLines)] {
		doc.ItemData = append(doc.ItemData, b.line(i, l, t))
	}
	doc.TotalSales, doc.TotalCommercialDiscount, doc.TotalItemsDiscount, doc.NetAmount = t.sales, t.commercial, t.items, t.net
	extra, _, extraSum := b.discounts("extraDiscounts", "", in.ExtraDiscounts, nil, t.net)
	doc.ExtraReceiptDiscountData = extra
	doc.TotalAmount = t.lines.Sub(extraSum)

	types := make([]string, 0, len(t.taxes))
	for typ := range t.taxes {
		types = append(types, typ)
	}
	slices.SortFunc(types, func(x, y string) int { return cmp.Or(cmp.Compare(len(x), len(y)), strings.Compare(x, y)) })
	for _, typ := range types {
		if a := t.taxes[typ]; !a.IsZero() {
			doc.TaxTotals = append(doc.TaxTotals, TaxTotal{TaxType: typ, Amount: a})
			if !a.Valid() {
				b.add("taxTotals", CodeOverflow, "the tax total is out of range")
			}
		}
	}
	totalEGP := doc.TotalAmount
	if doc.Header.Currency != "EGP" {
		totalEGP = totalEGP.Mul(doc.Header.ExchangeRate)
	}
	switch {
	case !t.sales.Valid() || !t.commercial.Valid() || !t.items.Valid() || !t.net.Valid() || !doc.TotalAmount.Valid() || !totalEGP.Valid():
		b.add("totalAmount", CodeOverflow, "the totals are out of range")
	case doc.TotalAmount.Sign() < 0:
		b.add("extraDiscounts", CodeOutOfRange, "must not exceed the total")
	}
	threshold := in.BuyerIDThreshold
	switch {
	case !b.nonNegative("buyerIDThreshold", threshold):
	case threshold.IsZero():
		threshold = eta.AmountFromInt(BuyerIDThresholdEGP)
	}
	if in.NoBuyerIDCheck {
		threshold = eta.Amount{}
	}
	doc.Buyer = b.buyer(in.Buyer, doc.Seller.RIN, totalEGP, threshold)
	doc.Contractor, doc.Beneficiary = b.shares(in, doc.TotalAmount)
	if len(b.errs) > 0 {
		return nil, b.errs
	}

	id, err := UUID(doc, in.Quirks)
	if err != nil {
		return nil, err
	}
	doc.Header.UUID = id
	body, err := doc.Marshal()
	if err != nil {
		return nil, err
	}
	return &Built{Doc: doc, UUID: id, Body: body, Total: doc.TotalAmount}, nil
}

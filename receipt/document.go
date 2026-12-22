// Package receipt builds, identifies and submits ETA B2C e-receipts, version
// 1.2. It follows the SDK and has been tested against fakes only, not against
// the real ETA; Quirks lists the points only pre-production can settle.
package receipt

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/i-ebraheem/go-eta"
)

// Limits and windows stated by the SDK. Build enforces the content ones; the
// time windows are the application's to watch.
const (
	MaxReceiptsPerSubmission = 500
	MaxSubmissionBytes       = 1_500_000 // 1.5 MB, the whole request
	MaxLines                 = 300
	// BuyerIDThresholdEGP is the total from which, equal or above, a person
	// must be identified by default. ETA's notice of August 2024 names 25,000
	// EGP and the receipt v1.2 SDK page says 150,000; it is unconfirmed whether
	// the notice covers receipts. The default is the stricter figure, as
	// identifying a buyer earlier than needed does no harm.
	BuyerIDThresholdEGP = 25_000
	SubmitWindow        = 24 * time.Hour       // after issuance
	ReturnWindow        = 540 * 24 * time.Hour // after the sale
	// A corrected receipt (referenceOldUUID) is accepted this long after
	// issuance: without, or with, a matching invalid receipt at ETA.
	CorrectionWindow              = 72 * time.Hour
	CorrectionWindowWithReference = 96 * time.Hour
)

// SubmitDeadline is the latest time to submit a receipt issued at issued:
// SubmitWindow later. A correction has its CorrectionDeadline instead.
func SubmitDeadline(issued time.Time) time.Time { return issued.Add(SubmitWindow) }

// CorrectionDeadline is the latest time ETA accepts the correction of a
// receipt (referenceOldUUID). issued is the issue time the SDK measures from;
// withReference says ETA holds the invalid receipt that is referred to.
func CorrectionDeadline(issued time.Time, withReference bool) time.Time {
	if withReference {
		return issued.Add(CorrectionWindowWithReference)
	}
	return issued.Add(CorrectionWindow)
}

// Kind is the kind of receipt.
type Kind string

// Kinds.
const (
	Sale                   Kind = "sale"
	Return                 Kind = "return"
	ReturnWithoutReference Kind = "return_without_reference"
)

// Quirks flips the points ETA's published material leaves open. The zero value
// is the default, taken from the SDK; none is confirmed against the real ETA.
type Quirks struct {
	// UpperCaseReceiptType sends "S" and "R"; the specification table says
	// "s" and "r", the samples use capitals.
	UpperCaseReceiptType bool
	// ReturnType, when set, replaces the return code, e.g. "SR".
	ReturnType string
	// UpperCaseUUID writes the uuid in capital hex.
	UpperCaseUUID bool
	// OmitEmptyUUIDFromHash hashes without the header's empty uuid field.
	OmitEmptyUUIDFromHash bool
	// OmitExemptTaxItem leaves out a zero-rate, zero-amount T1 item.
	OmitExemptTaxItem bool
	// OmitSignatures leaves the empty "signatures" list off the submission.
	OmitSignatures bool
	// QRKeepSeconds writes the QR link's time with seconds; the SDK's example
	// has none.
	QRKeepSeconds bool
	// KeepSpecialCharacters sends quotes, backslashes and control characters
	// as given. By default each becomes a space, so that JSON escaping cannot
	// make ETA's canonical text differ from ours.
	KeepSpecialCharacters bool
}

// Document is one receipt. Field order is the specification's and is part of
// its identity.
type Document struct {
	Header                   Header       `json:"header"`
	DocumentType             DocumentType `json:"documentType"`
	Seller                   Seller       `json:"seller"`
	Buyer                    Buyer        `json:"buyer"`
	ItemData                 []Item       `json:"itemData"`
	TotalSales               eta.Amount   `json:"totalSales"`
	TotalCommercialDiscount  eta.Amount   `json:"totalCommercialDiscount"`
	TotalItemsDiscount       eta.Amount   `json:"totalItemsDiscount"`
	ExtraReceiptDiscountData []Discount   `json:"extraReceiptDiscountData,omitempty"`
	NetAmount                eta.Amount   `json:"netAmount"`
	FeesAmount               eta.Amount   `json:"feesAmount"` // reserved: zero
	TotalAmount              eta.Amount   `json:"totalAmount"`
	TaxTotals                []TaxTotal   `json:"taxTotals,omitempty"`
	PaymentMethod            string       `json:"paymentMethod"`
	Adjustment               eta.Amount   `json:"adjustment"` // reserved: zero
	Contractor               *Contractor  `json:"contractor,omitempty"`
	Beneficiary              *Beneficiary `json:"beneficiary,omitempty"`
}

// Contractor is the part of the total a contractor pays. Never put a patient,
// doctor or diagnosis in any field.
type Contractor struct {
	Name   string     `json:"name,omitempty"`
	Amount eta.Amount `json:"amount"`
	Rate   eta.Amount `json:"rate,omitzero"`
}

// Beneficiary is the part of the total the buyer pays.
type Beneficiary struct {
	Amount eta.Amount `json:"amount"`
	Rate   eta.Amount `json:"rate,omitzero"`
}

// Header identifies a receipt.
type Header struct {
	DateTimeIssued      string      `json:"dateTimeIssued"`
	ReceiptNumber       string      `json:"receiptNumber"`
	UUID                string      `json:"uuid"`
	PreviousUUID        string      `json:"previousUUID"`
	ReferenceUUID       string      `json:"referenceUUID,omitempty"`
	ReferenceOldUUID    string      `json:"referenceOldUUID,omitempty"`
	Currency            string      `json:"currency"`
	ExchangeRate        eta.Amount  `json:"exchangeRate"` // 0 for EGP
	SOrderNameCode      string      `json:"sOrderNameCode,omitempty"`
	OrderDeliveryMode   string      `json:"orderdeliveryMode,omitempty"`
	GrossWeight         *eta.Amount `json:"grossWeight,omitempty"`
	NetWeight           *eta.Amount `json:"netWeight,omitempty"`
	DocumentUseReason   string      `json:"documentUseReason,omitempty"`
	SalesIssuedDateTime string      `json:"salesIssuedDateTime,omitempty"`
}

// DocumentType is the receipt type and version.
type DocumentType struct {
	ReceiptType string `json:"receiptType"`
	TypeVersion string `json:"typeVersion"`
}

// Seller is the taxpayer and point of sale.
type Seller struct {
	RIN                    string  `json:"rin"`
	CompanyTradeName       string  `json:"companyTradeName"`
	BranchCode             string  `json:"branchCode"`
	BranchAddress          Address `json:"branchAddress"`
	DeviceSerialNumber     string  `json:"deviceSerialNumber"`
	SyndicateLicenseNumber string  `json:"syndicateLicenseNumber,omitempty"`
	ActivityCode           string  `json:"activityCode"`
}

// Address is a branch address.
type Address struct {
	Country               string `json:"country"`
	Governate             string `json:"governate"`
	RegionCity            string `json:"regionCity"`
	Street                string `json:"street"`
	BuildingNumber        string `json:"buildingNumber"`
	PostalCode            string `json:"postalCode,omitempty"`
	Floor                 string `json:"floor,omitempty"`
	Room                  string `json:"room,omitempty"`
	Landmark              string `json:"landmark,omitempty"`
	AdditionalInformation string `json:"additionalInformation,omitempty"`
}

// Buyer is the customer. Type "" means P.
type Buyer struct {
	Type          string `json:"type"` // B, P or F
	ID            string `json:"id,omitempty"`
	Name          string `json:"name,omitempty"`
	MobileNumber  string `json:"mobileNumber,omitempty"`
	PaymentNumber string `json:"paymentNumber,omitempty"`
}

// Item is one receipt line.
type Item struct {
	InternalCode                 string        `json:"internalCode"`
	Description                  string        `json:"description"`
	ItemType                     string        `json:"itemType"`
	ItemCode                     string        `json:"itemCode"`
	UnitType                     string        `json:"unitType"`
	Quantity                     eta.Amount    `json:"quantity"`
	UnitPrice                    eta.Amount    `json:"unitPrice"` // before tax
	NetSale                      eta.Amount    `json:"netSale"`
	TotalSale                    eta.Amount    `json:"totalSale"`
	Total                        eta.Amount    `json:"total"`
	CommercialDiscountData       []Discount    `json:"commercialDiscountData,omitempty"`
	ItemDiscountData             []Discount    `json:"itemDiscountData,omitempty"`
	AdditionalCommercialDiscount *Discount     `json:"additionalCommercialDiscount,omitempty"`
	AdditionalItemDiscount       *Discount     `json:"additionalItemDiscount,omitempty"`
	ValueDifference              *eta.Amount   `json:"valueDifference,omitempty"`
	TaxableItems                 []TaxableItem `json:"taxableItems,omitempty"`
}

// Discount is a discount. A Rate above zero computes Amount from the base the
// SDK gives for its place; otherwise Amount is taken as given.
type Discount struct {
	Amount      eta.Amount `json:"amount"`
	Description string     `json:"description"`
	Rate        eta.Amount `json:"rate,omitzero"`
}

// TaxableItem is one tax on a line.
type TaxableItem struct {
	TaxType string     `json:"taxType"`
	Amount  eta.Amount `json:"amount"`
	SubType string     `json:"subType"`
	Rate    eta.Amount `json:"rate"`
}

// TaxTotal sums one tax type.
type TaxTotal struct {
	TaxType string     `json:"taxType"`
	Amount  eta.Amount `json:"amount"`
}

// Marshal returns the receipt's JSON without HTML escaping. These bytes are
// what gets stored and sent: never re-marshal a stored body.
func (d *Document) Marshal() ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(d); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

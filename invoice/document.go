// Package invoice builds, signs and submits ETA e-invoices and credit and
// debit notes. It has been tested against fakes and official SDK samples only,
// not against the real ETA.
package invoice

import (
	"bytes"
	"encoding/json"

	"github.com/i-ebraheem/go-eta"
)

// Document is an ETA invoice / credit note / debit note, domestic or export,
// document version 1.0 (SDK "documents/invoice-v1-0" and the export pages).
// Field names follow the official samples and
// Postman collection (internalID, branchID, signatureType).
type Document struct {
	Issuer                   Party       `json:"issuer"`
	Receiver                 Party       `json:"receiver"`
	DocumentType             string      `json:"documentType"`
	DocumentTypeVersion      string      `json:"documentTypeVersion"`
	DateTimeIssued           string      `json:"dateTimeIssued"`
	ServiceDeliveryDate      string      `json:"serviceDeliveryDate,omitempty"` // yyyy-MM-dd, Cairo
	TaxpayerActivityCode     string      `json:"taxpayerActivityCode"`
	InternalID               string      `json:"internalID"`
	PurchaseOrderReference   string      `json:"purchaseOrderReference,omitempty"`
	SalesOrderReference      string      `json:"salesOrderReference,omitempty"`
	Payment                  *Payment    `json:"payment,omitempty"`
	Delivery                 *Delivery   `json:"delivery,omitempty"`
	References               []string    `json:"references,omitempty"`
	InvoiceLines             []Line      `json:"invoiceLines"`
	TotalDiscountAmount      eta.Amount  `json:"totalDiscountAmount"`
	TotalSalesAmount         eta.Amount  `json:"totalSalesAmount"`
	NetAmount                eta.Amount  `json:"netAmount"`
	TaxTotals                []TaxTotal  `json:"taxTotals"`
	TotalAmount              eta.Amount  `json:"totalAmount"`
	ExtraDiscountAmount      eta.Amount  `json:"extraDiscountAmount"`
	TotalItemsDiscountAmount eta.Amount  `json:"totalItemsDiscountAmount"`
	Signatures               []Signature `json:"signatures,omitempty"`
}

// Party is the issuer or receiver.
type Party struct {
	Address PartyAddress `json:"address"`
	Type    string       `json:"type"`
	ID      string       `json:"id,omitempty"`
	Name    string       `json:"name,omitempty"`
}

// PartyAddress is an ETA address. BranchID is only sent for the issuer.
type PartyAddress struct {
	BranchID              string `json:"branchID,omitempty"`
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

// Payment says how to pay. Every field is optional.
type Payment struct {
	BankName        string `json:"bankName,omitempty"`
	BankAddress     string `json:"bankAddress,omitempty"`
	BankAccountNo   string `json:"bankAccountNo,omitempty"`
	BankAccountIBAN string `json:"bankAccountIBAN,omitempty"`
	SwiftCode       string `json:"swiftCode,omitempty"`
	Terms           string `json:"terms,omitempty"`
}

// Delivery says how the goods travel. Every field is optional.
type Delivery struct {
	Approach        string      `json:"approach,omitempty"`
	Packaging       string      `json:"packaging,omitempty"`
	DateValidity    string      `json:"dateValidity,omitempty"` // as 2015-02-13T13:15:00Z
	ExportPort      string      `json:"exportPort,omitempty"`
	CountryOfOrigin string      `json:"countryOfOrigin,omitempty"`
	GrossWeight     *eta.Amount `json:"grossWeight,omitempty"` // kilograms
	NetWeight       *eta.Amount `json:"netWeight,omitempty"`   // kilograms
	Terms           string      `json:"terms,omitempty"`
}

// Line is one invoice line.
type Line struct {
	Description      string        `json:"description"`
	ItemType         string        `json:"itemType"`
	ItemCode         string        `json:"itemCode"`
	UnitType         string        `json:"unitType"`
	WeightUnitType   string        `json:"weightUnitType,omitempty"` // exports
	WeightQuantity   *eta.Amount   `json:"weightQuantity,omitempty"` // exports
	Quantity         eta.Amount    `json:"quantity"`
	InternalCode     string        `json:"internalCode,omitempty"`
	SalesTotal       eta.Amount    `json:"salesTotal"`
	Total            eta.Amount    `json:"total"`
	ValueDifference  eta.Amount    `json:"valueDifference"`
	TotalTaxableFees eta.Amount    `json:"totalTaxableFees"`
	NetTotal         eta.Amount    `json:"netTotal"`
	ItemsDiscount    eta.Amount    `json:"itemsDiscount"`
	UnitValue        UnitValue     `json:"unitValue"`
	Discount         *Discount     `json:"discount,omitempty"`
	TaxableItems     []TaxableItem `json:"taxableItems"`
}

// UnitValue is the unit price. AmountSold and the exchange rate are only sent
// for a currency other than EGP.
type UnitValue struct {
	CurrencySold         string      `json:"currencySold"`
	AmountEGP            eta.Amount  `json:"amountEGP"`
	AmountSold           *eta.Amount `json:"amountSold,omitempty"`
	CurrencyExchangeRate *eta.Amount `json:"currencyExchangeRate,omitempty"`
}

// Discount is a line discount (rate in percent).
type Discount struct {
	Rate   eta.Amount `json:"rate"`
	Amount eta.Amount `json:"amount"`
}

// TaxableItem is one tax on a line (rate in percent).
type TaxableItem struct {
	TaxType string     `json:"taxType"`
	Amount  eta.Amount `json:"amount"`
	SubType string     `json:"subType"`
	Rate    eta.Amount `json:"rate"`
}

// TaxTotal sums one tax type over the document.
type TaxTotal struct {
	TaxType string     `json:"taxType"`
	Amount  eta.Amount `json:"amount"`
}

// Signature is an issuer ("I") or service provider ("S") CAdES-BES value.
type Signature struct {
	SignatureType string `json:"signatureType"`
	Value         string `json:"value"`
}

// ETA document types. The domestic ones are capitals, as in ETA's samples; the
// export ones lower case, as their SDK pages state.
const (
	TypeInvoice          = "I"
	TypeCreditNote       = "C"
	TypeDebitNote        = "D"
	TypeExportInvoice    = "ei"
	TypeExportCreditNote = "ec"
	TypeExportDebitNote  = "ed"
)

// Document versions. Version09 is unsigned and meant for pre-production only;
// nothing here enforces the environment.
const (
	Version10 = "1.0"
	Version09 = "0.9"
)

// Marshal returns the document's JSON without HTML escaping. These bytes are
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

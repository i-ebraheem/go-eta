package receipt_test

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/receipt"
)

// Build a receipt, print its QR code text and submit it. It needs a registered
// point of sale, so it is compiled but not run.
func Example() {
	ctx := context.Background()
	client, err := eta.New(eta.Options{Environment: eta.EnvPreprod,
		ClientID: os.Getenv("ETA_CLIENT_ID"), ClientSecret: os.Getenv("ETA_CLIENT_SECRET"),
		POS: &eta.POSCredentials{Serial: "POS1", OSVersion: "os", ModelFramework: "1",
			PreSharedKey: os.Getenv("ETA_PRESHARED_KEY")}})
	if err != nil {
		log.Fatal(err)
	}

	issued := time.Now()
	built, err := receipt.Build(receipt.Input{
		Kind: receipt.Sale, Number: "R-1", IssuedAt: issued,
		PreviousUUID: "", // this point of sale's previous receipt
		Seller: receipt.Seller{RIN: "113317713", CompanyTradeName: "Shop", BranchCode: "0",
			DeviceSerialNumber: "POS1", ActivityCode: "4772",
			BranchAddress: receipt.Address{Country: "EG", Governate: "Cairo", RegionCity: "Nasr City",
				Street: "Street", BuildingNumber: "1"}},
		Lines: []receipt.Line{{
			InternalCode: "P1", Description: "Item", ItemType: "EGS", ItemCode: "EG-113317713-P1", UnitType: "EA",
			Quantity: eta.MustAmount("3"), UnitPrice: eta.MustAmount("11.40"), TaxInclusive: true,
			Taxes: []receipt.Tax{{Type: "T1", SubType: "V009", Rate: eta.MustAmount("14")}},
		}},
	})
	if err != nil {
		log.Fatal(err) // eta.FieldErrors
	}
	// Store built.Body and built.UUID with the sale, then print the receipt.
	fmt.Println(receipt.QR(client.Endpoints().Portal, built.UUID, issued, built.Total, "113317713", receipt.Quirks{}))

	result, err := receipt.Submit(ctx, client, [][]byte{built.Body}, receipt.Quirks{})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.SubmissionUUID, len(result.RejectedDocuments))
}

package invoice_test

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/invoice"
	"github.com/i-ebraheem/go-eta/signer"
)

// Build, sign and submit one invoice. It needs real credentials, so it is
// compiled but not run.
func Example() {
	ctx := context.Background()
	client, err := eta.New(eta.Options{Environment: eta.EnvPreprod,
		ClientID: os.Getenv("ETA_CLIENT_ID"), ClientSecret: os.Getenv("ETA_CLIENT_SECRET")})
	if err != nil {
		log.Fatal(err)
	}

	address := invoice.PartyAddress{BranchID: "0", Country: "EG", Governate: "Cairo",
		RegionCity: "Nasr City", Street: "Street", BuildingNumber: "1"}
	doc, err := invoice.Build(invoice.Input{
		Type: invoice.TypeInvoice, IssuedAt: time.Now().Add(-time.Minute),
		ActivityCode: "4620", InternalID: "INV-1",
		Issuer:   invoice.Party{Type: "B", ID: "113317713", Name: "Issuer Co", Address: address},
		Receiver: invoice.Party{Type: "B", ID: "200300400", Name: "Receiver Co", Address: address},
		Lines: []invoice.LineInput{{
			Description: "Steel sheet", ItemType: "EGS", ItemCode: "EG-113317713-SH1", UnitType: "KGM",
			Quantity: eta.MustAmount("10"), UnitPrice: eta.MustAmount("45.50"),
			Taxes: []invoice.TaxInput{{Type: "T1", SubType: "V009", Rate: eta.MustAmount("14")}},
		}},
	})
	if err != nil {
		log.Fatal(err) // eta.FieldErrors: every problem at once
	}

	seal, err := signer.OpenPKCS12File("seal.pfx", os.Getenv("ETA_PFX_PASSWORD"))
	if err != nil {
		log.Fatal(err)
	}
	defer seal.Close()
	signed, err := invoice.Sign(ctx, seal, doc, time.Now())
	if err != nil {
		log.Fatal(err)
	}
	// signed.Body is what to store and send, byte for byte.
	result, err := invoice.Submit(ctx, client, [][]byte{signed.Body})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.SubmissionUUID, len(result.RejectedDocuments))
}

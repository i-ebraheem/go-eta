package invoice_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/cades"
	"github.com/i-ebraheem/go-eta/etatest"
	"github.com/i-ebraheem/go-eta/invoice"
	"github.com/i-ebraheem/go-eta/signer"
)

func testSigner(t *testing.T) signer.Signer {
	t.Helper()
	key, cert, err := etatest.Certificate("113317713", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s, err := signer.FromKey(key, cert)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const awkward = `Pipe & <fittings> "10mm" \ مواسير`

func awkwardDoc(t *testing.T, internalID string) *invoice.Document {
	t.Helper()
	in := testInput()
	in.InternalID = internalID
	in.Lines[0].Description = awkward
	doc, err := invoice.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestSign(t *testing.T) {
	s := testSigner(t)
	ctx := context.Background()
	doc := awkwardDoc(t, "A-1")
	doc.Signatures = []invoice.Signature{{SignatureType: "I", Value: "stale"}}
	signed, err := invoice.Sign(ctx, s, doc, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if doc.Signatures[0].Value != "stale" {
		t.Error("Sign changed the document")
	}
	// no HTML escaping in the stored bytes
	if !bytes.Contains(signed.Body, []byte(`"description":"Pipe & <fittings> \"10mm\" \\ مواسير"`)) {
		t.Errorf("body %s", signed.Body)
	}
	canonical, err := eta.Serialize(signed.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(canonical, `"DESCRIPTION""Pipe & <fittings> \"10mm\" \\ مواسير"`) {
		t.Errorf("canonical %s", canonical)
	}
	_, value, _ := strings.Cut(string(signed.Body), `"signatures":[{"signatureType":"I","value":"`)
	value, _, _ = strings.Cut(value, `"`)
	der, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cades.Verify(der, []byte(canonical)); err != nil {
		t.Fatal(err)
	}
	if h, err := invoice.Hash(signed.Body); err != nil || h != signed.Hash || len(h) != 64 {
		t.Errorf("hash %s %s %v", h, signed.Hash, err)
	}

	// The algorithm switch reaches the signature.
	other, err := invoice.Sign(ctx, s, doc, time.Now(), cades.WithSHA256WithRSA())
	if err != nil {
		t.Fatal(err)
	}
	_, value, _ = strings.Cut(string(other.Body), `"signatures":[{"signatureType":"I","value":"`)
	value, _, _ = strings.Cut(value, `"`)
	der, err = base64.StdEncoding.DecodeString(value)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := cades.Verify(der, []byte(canonical)); err != nil || p.SignatureAlgorithm.String() != "1.2.840.113549.1.1.11" {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := invoice.Sign(ctx, s, doc, time.Now().Add(48*time.Hour)); !errors.Is(err, invoice.ErrCertExpired) {
		t.Errorf("expired: %v", err)
	}
	if _, err := invoice.Sign(ctx, s, doc, time.Now().Add(-48*time.Hour)); !errors.Is(err, invoice.ErrCertNotYetValid) {
		t.Errorf("not yet valid: %v", err)
	}
	if _, err := invoice.Sign(ctx, nil, doc, time.Now()); !errors.Is(err, signer.ErrNotConfigured) {
		t.Errorf("no signer: %v", err)
	}
	doc.DocumentTypeVersion = invoice.Version09
	unsigned, err := invoice.Sign(ctx, nil, doc, time.Now())
	if err != nil || bytes.Contains(unsigned.Body, []byte("signatures")) {
		t.Errorf("0.9: %s %v", unsigned.Body, err)
	}
}

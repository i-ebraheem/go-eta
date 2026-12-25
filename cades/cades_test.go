package cades

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/signer"

	pkcs12 "software.sslmate.com/src/go-pkcs12"
)

// testCert creates a self-signed RSA certificate valid for validFor.
func testCert(t *testing.T, validFor time.Duration) (*rsa.PrivateKey, *x509.Certificate) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(0x5EED),
		Subject:      pkix.Name{CommonName: "ETA Test Signer", Organization: []string{"ETA Test Co"}, Country: []string{"EG"}},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(validFor),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageContentCommitment,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return key, cert
}

func testSigner(t *testing.T) signer.Signer {
	key, cert := testCert(t, 365*24*time.Hour)
	s, err := signer.FromKey(key, cert)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSignStructure(t *testing.T) {
	s := testSigner(t)
	data := []byte(`"ISSUER""TYPE""B"`)
	now := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	der, err := Sign(context.Background(), s, data, now)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Verify(der, data)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !p.ContentType.Equal(SignedContentType()) {
		t.Errorf("content type %v", p.ContentType)
	}
	if !p.SigningTime.Equal(now) {
		t.Errorf("signing time %v", p.SigningTime)
	}
	if p.Certificate.Subject.CommonName != "ETA Test Signer" {
		t.Errorf("cert %v", p.Certificate.Subject)
	}
	md := sha256.Sum256(data)
	if string(p.MessageDigest) != string(md[:]) {
		t.Error("message digest is not SHA-256 of the serialized data")
	}
	// Tampered content must fail.
	if _, err := Verify(der, []byte("other")); err == nil {
		t.Error("tampered data verified")
	}

	// Detached: the encapsulated content has no eContent.
	var ci contentInfo
	asn1.Unmarshal(der, &ci)
	var sd signedData
	if _, err := asn1.Unmarshal(ci.Content.Bytes, &sd); err != nil {
		t.Fatal(err)
	}
	if sd.Version != 3 || len(sd.DigestAlgorithms) != 1 || !sd.DigestAlgorithms[0].Algorithm.Equal(oidSHA256) {
		t.Errorf("signed data header: %+v", sd)
	}
	// encapContentInfo ignores fields it does not declare, so read it raw.
	var raw struct {
		Version          int
		DigestAlgorithms asn1.RawValue
		EncapContentInfo asn1.RawValue
	}
	if _, err := asn1.Unmarshal(ci.Content.Bytes, &raw); err != nil {
		t.Fatal(err)
	}
	var contentType asn1.ObjectIdentifier
	if rest, err := asn1.Unmarshal(raw.EncapContentInfo.Bytes, &contentType); err != nil || len(rest) > 0 {
		t.Errorf("not detached: %x %v", rest, err)
	}

	// Cross-check with OpenSSL when it is installed.
	if _, err := exec.LookPath("openssl"); err == nil {
		dir := t.TempDir()
		write := func(name string, b []byte) string {
			p := filepath.Join(dir, name)
			os.WriteFile(p, b, 0o600)
			return p
		}
		sigP := write("sig.der", der)
		dataP := write("data.txt", data)
		certP := write("cert.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}))
		out, err := exec.Command("openssl", "cms", "-verify", "-binary", "-inform", "DER", "-in", sigP, "-content", dataP,
			"-CAfile", certP, "-purpose", "any", "-out", os.DevNull).CombinedOutput()
		if err != nil {
			t.Errorf("openssl cms -verify failed: %v\n%s", err, out)
		}
		out, _ = exec.Command("openssl", "cms", "-cmsout", "-print", "-inform", "DER", "-in", sigP).CombinedOutput()
		for _, want := range []string{"id-smime-aa-signingCertificateV2", "signingTime", "messageDigest", "contentType"} {
			if !strings.Contains(string(out), want) {
				t.Errorf("openssl print lacks %s", want)
			}
		}
	}
}

func TestPKCS12Signer(t *testing.T) {
	key, cert := testCert(t, 30*24*time.Hour)
	pfx, err := pkcs12.Modern.Encode(key, cert, nil, "secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := signer.LoadPKCS12(pfx, "wrong"); err == nil {
		t.Fatal("wrong password accepted")
	}
	s, err := signer.Open(signer.Config{Kind: signer.KindPKCS12, PFXData: pfx, Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	info, err := signer.Test(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if info.Subject == "" || info.KeyType != "RSA 2048" || len(info.Thumbprint) != 40 {
		t.Errorf("info %+v", info)
	}
	if _, err := signer.Open(signer.Config{Kind: signer.KindWindowsStore, Thumbprint: "AB"}); err == nil && os.PathSeparator == '/' {
		t.Error("windows store should be unsupported here")
	}
}

// The official signed sample (files/one-doc-I.json) carries a real ETA CAdES
// signature: our parser/verifier must accept it, and its message digest must
// be SHA-256 of our serialization of the same document.
func TestVerifySDKSignedSample(t *testing.T) {
	raw, err := os.ReadFile("../testdata/one-doc-I.json")
	if err != nil {
		t.Fatal(err)
	}
	ser, err := eta.Serialize(raw)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Signatures []struct {
			SignatureType string `json:"signatureType"`
			Value         string `json:"value"`
		} `json:"signatures"`
	}
	if err := json.Unmarshal(trimBOM(raw), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Signatures) == 0 || doc.Signatures[0].SignatureType != "I" {
		t.Fatalf("signatures: %+v", doc.Signatures)
	}
	der, err := base64.StdEncoding.DecodeString(doc.Signatures[0].Value)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Verify(der, []byte(ser))
	if err != nil {
		t.Fatalf("verify official sample: %v", err)
	}
	if !p.ContentType.Equal(oidDigestedData) {
		t.Errorf("official content type %v", p.ContentType)
	}
	if !p.SignatureAlgorithm.Equal(oidRSAEncryption) {
		t.Errorf("official signature algorithm %v", p.SignatureAlgorithm)
	}
	if n := len(certificates(t, der)); n != 1 {
		t.Errorf("official sample embeds %d certificates", n)
	}
}

func trimBOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xef && b[1] == 0xbb && b[2] == 0xbf {
		return b[3:]
	}
	return b
}

// certificates returns what a CMS signature embeds.
func certificates(t *testing.T, der []byte) []*x509.Certificate {
	t.Helper()
	var ci contentInfo
	var sd signedData
	if _, err := asn1.Unmarshal(der, &ci); err != nil {
		t.Fatal(err)
	}
	if _, err := asn1.Unmarshal(ci.Content.Bytes, &sd); err != nil {
		t.Fatal(err)
	}
	certs, err := x509.ParseCertificates(sd.Certificates.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return certs
}

// A bundle with a CA chain still signs with the signer certificate only.
func TestSignerCertificateOnly(t *testing.T) {
	key, cert := testCert(t, time.Hour)
	_, ca := testCert(t, time.Hour)
	pfx, err := pkcs12.Modern.Encode(key, cert, []*x509.Certificate{ca}, "secret")
	if err != nil {
		t.Fatal(err)
	}
	s, err := signer.LoadPKCS12(pfx, "secret")
	if err != nil {
		t.Fatal(err)
	}
	der, err := Sign(context.Background(), s, []byte("data"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if certs := certificates(t, der); len(certs) != 1 || !certs[0].Equal(cert) {
		t.Errorf("%d certificates embedded", len(certs))
	}
}

func TestSignatureAlgorithms(t *testing.T) {
	s := testSigner(t)
	data := []byte("data")
	for _, c := range []struct {
		want asn1.ObjectIdentifier
		opts []Option
	}{{oidRSAEncryption, nil}, {oidSHA256WithRSA, []Option{WithSHA256WithRSA()}}} {
		der, err := Sign(context.Background(), s, data, time.Now(), c.opts...)
		if err != nil {
			t.Fatal(err)
		}
		p, err := Verify(der, data)
		if err != nil || !p.SignatureAlgorithm.Equal(c.want) {
			t.Fatalf("%v: %+v %v", c.want, p, err)
		}
		if _, err := exec.LookPath("openssl"); err != nil {
			continue
		}
		dir := t.TempDir()
		write := func(name string, b []byte) string {
			p := filepath.Join(dir, name)
			os.WriteFile(p, b, 0o600)
			return p
		}
		out, err := exec.Command("openssl", "cms", "-verify", "-binary", "-inform", "DER", "-in", write("sig.der", der),
			"-content", write("data.txt", data), "-purpose", "any", "-out", os.DevNull, "-CAfile",
			write("cert.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}))).CombinedOutput()
		if err != nil {
			t.Errorf("openssl cms -verify (%v): %v\n%s", c.want, err, out)
		}
	}
}

func TestVerifyErrorsSayWhy(t *testing.T) {
	data := []byte("data")
	der, err := Sign(context.Background(), testSigner(t), data, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var ci contentInfo
	var sd signedData
	if _, err := asn1.Unmarshal(der, &ci); err != nil {
		t.Fatal(err)
	}
	if _, err := asn1.Unmarshal(ci.Content.Bytes, &sd); err != nil {
		t.Fatal(err)
	}
	sd.Certificates = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true}
	inner, err := asn1.Marshal(sd)
	if err != nil {
		t.Fatal(err)
	}
	bare, err := asn1.Marshal(contentInfo{ContentType: oidSignedData,
		Content: asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: inner}})
	if err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string][]byte{"trailing data": append(der, 0), "no certificate": bare} {
		if _, err := Verify(bad, data); err == nil || strings.Contains(err.Error(), "<nil>") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

package signer_test

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkcs12 "software.sslmate.com/src/go-pkcs12"

	"github.com/i-ebraheem/go-eta/signer"
)

func selfSigned(t *testing.T, key crypto.Signer) *x509.Certificate {
	t.Helper()
	tpl := &x509.Certificate{SerialNumber: big.NewInt(255), Subject: pkix.Name{CommonName: "test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func TestLoadPKCS12(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, keyType string
		key           crypto.Signer
		encoder       *pkcs12.Encoder
	}{
		{"RSA modern", "RSA 2048", rsaKey, pkcs12.Modern},
		{"RSA legacy", "RSA 2048", rsaKey, pkcs12.LegacyDES},
		{"ECDSA", "ECDSA P-256", ecKey, pkcs12.Modern},
	} {
		t.Run(c.name, func(t *testing.T) {
			cert := selfSigned(t, c.key)
			pfx, err := c.encoder.Encode(c.key, cert, nil, "password")
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "cert.pfx")
			if err := os.WriteFile(path, pfx, 0o600); err != nil {
				t.Fatal(err)
			}
			for _, cfg := range []signer.Config{
				{Kind: signer.KindPKCS12, PFXData: pfx, Password: "password"},
				{Kind: signer.KindPKCS12, PFXPath: path, Password: "password"},
			} {
				s, err := signer.Open(cfg)
				if err != nil {
					t.Fatal(err)
				}
				info, err := signer.Test(context.Background(), s)
				if err != nil || info.KeyType != c.keyType || info.Serial != "FF" || !s.Certificate().Equal(cert) {
					t.Errorf("%+v %v", info, err)
				}
				digest := sha256.Sum256([]byte("data"))
				sig, err := s.SignDigest(context.Background(), digest[:], crypto.SHA256)
				if err != nil || signer.Verify(cert, digest[:], crypto.SHA256, sig) != nil {
					t.Errorf("signature: %v", err)
				}
				if err := s.Close(); err != nil {
					t.Error(err)
				}
			}
			_, err = signer.LoadPKCS12(pfx, "wrong")
			if !errors.Is(err, pkcs12.ErrIncorrectPassword) || strings.Contains(err.Error(), "wrong") {
				t.Errorf("wrong password: %v", err)
			}
		})
	}
	if _, err := signer.LoadPKCS12([]byte("not a bundle"), ""); err == nil {
		t.Error("garbage accepted")
	}
	if _, err := signer.Open(signer.Config{}); !errors.Is(err, signer.ErrNotConfigured) {
		t.Error(err)
	}
}

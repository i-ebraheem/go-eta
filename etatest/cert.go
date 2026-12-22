package etatest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"time"

	pkcs12 "software.sslmate.com/src/go-pkcs12"
)

// Certificate creates a self-signed RSA-2048 signing certificate valid for
// validFor, shaped like an ETA eSeal (organizationIdentifier VATEG-<rin>).
func Certificate(rin string, validFor time.Duration) (*rsa.PrivateKey, *x509.Certificate, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, err
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject: pkix.Name{CommonName: "ETA Test eSeal", Organization: []string{"ETA Test Co"}, Country: []string{"EG"},
			ExtraNames: []pkix.AttributeTypeAndValue{{Type: []int{2, 5, 4, 97}, Value: "VATEG-" + rin}}},
		NotBefore: time.Now().Add(-time.Hour),
		NotAfter:  time.Now().Add(validFor),
		KeyUsage:  x509.KeyUsageDigitalSignature | x509.KeyUsageContentCommitment,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	return key, cert, err
}

// PFX returns a password-protected PKCS#12 bundle with a fresh test certificate.
func PFX(rin, password string, validFor time.Duration) ([]byte, *x509.Certificate, error) {
	key, cert, err := Certificate(rin, validFor)
	if err != nil {
		return nil, nil, err
	}
	b, err := pkcs12.Modern.Encode(key, cert, nil, password)
	return b, cert, err
}

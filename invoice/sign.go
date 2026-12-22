package invoice

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/cades"
	"github.com/i-ebraheem/go-eta/signer"
)

// Certificate validity errors returned by Sign.
var (
	ErrCertExpired     = errors.New("the signing certificate has expired")
	ErrCertNotYetValid = errors.New("the signing certificate is not valid yet")
)

// Signed is a document ready to store and send.
type Signed struct {
	Body []byte // the exact JSON to submit
	Hash string // hex SHA-256 of the canonical serialization
}

// Hash returns the hex SHA-256 of a document body's canonical serialization,
// for applications that record it from a stored body.
func Hash(body []byte) (string, error) {
	canonical, err := eta.Serialize(body)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:]), nil
}

// Sign marshals doc and signs it with s, replacing any signatures; doc itself
// is not changed. Version 0.9 documents are left unsigned and s may be nil.
// The certificate must be valid at now; that is checked before the key is
// used. opts change the signature, for example cades.WithSHA256WithRSA.
func Sign(ctx context.Context, s signer.Signer, doc *Document, now time.Time, opts ...cades.Option) (Signed, error) {
	d := *doc
	d.Signatures = nil
	body, err := d.Marshal()
	if err != nil {
		return Signed{}, err
	}
	canonical, err := eta.Serialize(body)
	if err != nil {
		return Signed{}, err
	}
	sum := sha256.Sum256([]byte(canonical))
	hash := hex.EncodeToString(sum[:])
	if d.DocumentTypeVersion == Version09 {
		return Signed{Body: body, Hash: hash}, nil
	}
	if s == nil {
		return Signed{}, signer.ErrNotConfigured
	}
	cert := s.Certificate()
	if cert == nil {
		return Signed{}, errors.New("signer has no certificate")
	}
	if now.After(cert.NotAfter) {
		return Signed{}, fmt.Errorf("%w (on %s)", ErrCertExpired, cert.NotAfter.Format("2006-01-02"))
	}
	if now.Before(cert.NotBefore) {
		return Signed{}, fmt.Errorf("%w (until %s)", ErrCertNotYetValid, cert.NotBefore.Format("2006-01-02"))
	}
	value, err := cades.SignBase64(ctx, s, []byte(canonical), now, opts...)
	if err != nil {
		return Signed{}, err
	}
	d.Signatures = []Signature{{SignatureType: "I", Value: value}}
	body, err = d.Marshal()
	if err != nil {
		return Signed{}, err
	}
	return Signed{Body: body, Hash: hash}, nil
}

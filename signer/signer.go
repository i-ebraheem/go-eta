// Package signer provides the private-key operations used to sign ETA
// e-invoices. A Signer exposes its certificate and signs a pre-computed
// digest; the CMS (CAdES-BES) structure around it is built by package cades.
//
// Implementations are pure Go (release builds use CGO_ENABLED=0):
//   - PKCS12: a .pfx/.p12 file with a password (HSM exports, testing).
//   - WindowsStore: a certificate in the Windows "MY" store whose private key
//     lives on a USB token or smart card (CNG/NCrypt via syscall). Windows only.
//
// The interface only needs a digest, so a remote signer (for example a desktop
// client signing on behalf of a hosted server) can implement it later by
// forwarding the digest and returning the signature.
package signer

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Signer signs digests with the private key that belongs to Certificate.
type Signer interface {
	// Certificate is the signing certificate (end-entity).
	Certificate() *x509.Certificate
	// SignDigest signs digest, which is the output of hash. RSA keys produce a
	// PKCS#1 v1.5 signature; ECDSA keys produce an ASN.1 (r, s) signature.
	SignDigest(ctx context.Context, digest []byte, hash crypto.Hash) ([]byte, error)
	// Close releases key handles. It is safe to call more than once.
	Close() error
}

// Config selects and configures a signer. Its JSON form leaves the secrets
// out, so that an application can store it and keep them elsewhere.
type Config struct {
	// Kind is "pkcs12" or "windows_store".
	Kind string `json:"kind"`
	// PKCS#12: either a path on this machine or the raw file bytes.
	PFXPath  string `json:"pfx_path"`
	PFXData  []byte `json:"-"`
	Password string `json:"-"`
	// Windows store: select by SHA-1 thumbprint (hex) or by a substring of
	// the subject, which prefers a currently valid certificate. Store is "MY" by
	// default; LocalMachine selects the machine store instead of the current
	// user's.
	Thumbprint   string `json:"thumbprint"`
	Subject      string `json:"subject"`
	Store        string `json:"store"`
	LocalMachine bool   `json:"local_machine"`
	// PIN is set silently on the CNG key when non-empty, so background jobs
	// do not show a PIN dialog. Leave empty to let the token middleware prompt.
	// A token locks after a few wrong PINs: keep it in memory only, and clear a
	// stored one after ErrPIN, or each restart costs one try.
	PIN string `json:"-"`
}

// Kinds of signer.
const (
	KindPKCS12       = "pkcs12"
	KindWindowsStore = "windows_store"
)

// ErrNotConfigured is returned when no signer kind is selected.
var ErrNotConfigured = errors.New("no signer configured")

// ErrUnsupported is returned by the Windows store signer on other platforms.
var ErrUnsupported = errors.New("the Windows certificate store is only available on Windows")

// Open builds the signer described by cfg.
func Open(cfg Config) (Signer, error) {
	switch cfg.Kind {
	case KindPKCS12:
		if len(cfg.PFXData) > 0 {
			return LoadPKCS12(cfg.PFXData, cfg.Password)
		}
		if cfg.PFXPath == "" {
			return nil, errors.New("pkcs12 signer: no file configured")
		}
		return OpenPKCS12File(cfg.PFXPath, cfg.Password)
	case KindWindowsStore:
		return OpenWindowsStore(cfg)
	case "":
		return nil, ErrNotConfigured
	default:
		return nil, fmt.Errorf("unknown signer kind %q", cfg.Kind)
	}
}

// PeekCertificate returns the configured certificate without using the
// private key (no token or PIN interaction), for display and expiry checks.
func PeekCertificate(cfg Config) (*x509.Certificate, error) {
	switch cfg.Kind {
	case KindWindowsStore:
		return WindowsStoreCertificate(cfg)
	case "":
		return nil, ErrNotConfigured
	}
	s, err := Open(cfg)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	return s.Certificate(), nil
}

// Info summarises a certificate for display.
type Info struct {
	Subject    string    `json:"subject"`
	Issuer     string    `json:"issuer"`
	Serial     string    `json:"serial"`
	Thumbprint string    `json:"thumbprint"`
	NotBefore  time.Time `json:"not_before"`
	NotAfter   time.Time `json:"not_after"`
	KeyType    string    `json:"key_type"`
}

// Describe returns display information for cert.
func Describe(cert *x509.Certificate) Info {
	kt := fmt.Sprintf("%T", cert.PublicKey)
	switch k := cert.PublicKey.(type) {
	case *rsa.PublicKey:
		kt = fmt.Sprintf("RSA %d", k.N.BitLen())
	case *ecdsa.PublicKey:
		kt = "ECDSA " + k.Curve.Params().Name
	}
	return Info{
		Subject: cert.Subject.String(), Issuer: cert.Issuer.String(), Serial: strings.ToUpper(cert.SerialNumber.Text(16)),
		Thumbprint: Thumbprint(cert), NotBefore: cert.NotBefore, NotAfter: cert.NotAfter, KeyType: kt,
	}
}

// Thumbprint is the uppercase hex SHA-1 of the DER certificate, as Windows shows it.
func Thumbprint(cert *x509.Certificate) string {
	return fmt.Sprintf("%X", sha1Sum(cert.Raw))
}

// Test signs a random digest and verifies it against the certificate's
// public key. It proves the key is reachable (token inserted, PIN correct).
func Test(ctx context.Context, s Signer) (Info, error) {
	cert := s.Certificate()
	if cert == nil {
		return Info{}, errors.New("signer has no certificate")
	}
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	digest := sha256.Sum256(buf)
	sig, err := s.SignDigest(ctx, digest[:], crypto.SHA256)
	if err != nil {
		return Describe(cert), err
	}
	if err := Verify(cert, digest[:], crypto.SHA256, sig); err != nil {
		return Describe(cert), fmt.Errorf("signature does not match the certificate: %w", err)
	}
	return Describe(cert), nil
}

// Verify checks a digest signature produced by SignDigest.
func Verify(cert *x509.Certificate, digest []byte, h crypto.Hash, sig []byte) error {
	switch pub := cert.PublicKey.(type) {
	case *rsa.PublicKey:
		return rsa.VerifyPKCS1v15(pub, h, digest, sig)
	case *ecdsa.PublicKey:
		if !ecdsa.VerifyASN1(pub, digest, sig) {
			return errors.New("ecdsa verification failed")
		}
		return nil
	default:
		return fmt.Errorf("unsupported public key %T", cert.PublicKey)
	}
}

// Errors of signers whose key is on a token or smart card. Test for them with
// errors.Is.
var (
	// ErrPIN means the PIN was wrong, or, with a PIN supplied, that something
	// failed which cannot be told apart from a wrong PIN. The signer that
	// returns it never uses the key again.
	ErrPIN = errors.New("the token did not accept the PIN")
	// ErrPINBlocked means the token is locked. The signer that returns it never
	// uses the key again.
	ErrPINBlocked = errors.New("the token PIN is blocked")
	// ErrNoToken means the token or its reader is not there.
	ErrNoToken = errors.New("no token or smart card is available")
	// ErrCancelled means the PIN prompt or the operation was cancelled.
	ErrCancelled = errors.New("signing was cancelled")
)

// keySigner adapts an in-memory crypto.Signer.
type keySigner struct {
	key  crypto.Signer
	cert *x509.Certificate
}

// FromKey wraps an in-memory key and certificate (used by PKCS12 and tests).
func FromKey(key crypto.Signer, cert *x509.Certificate) (Signer, error) {
	if key == nil || cert == nil {
		return nil, errors.New("key and certificate are required")
	}
	if !publicKeysEqual(key.Public(), cert.PublicKey) {
		return nil, errors.New("private key does not match the certificate")
	}
	return &keySigner{key: key, cert: cert}, nil
}

func (k *keySigner) Certificate() *x509.Certificate { return k.cert }
func (k *keySigner) Close() error                   { return nil }
func (k *keySigner) SignDigest(_ context.Context, digest []byte, h crypto.Hash) ([]byte, error) {
	return k.key.Sign(rand.Reader, digest, h)
}

func publicKeysEqual(a, b crypto.PublicKey) bool {
	type eq interface{ Equal(crypto.PublicKey) bool }
	if e, ok := a.(eq); ok {
		return e.Equal(b)
	}
	return false
}

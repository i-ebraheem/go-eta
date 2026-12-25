//go:build windows

package signer

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/x509"
	"encoding/asn1"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The Windows signer finds a certificate in a system store and signs with its
// CNG (NCrypt) key. USB tokens used in Egypt (ePass, SafeNet, ...) register
// their certificates in the current user's "MY" store through a smart-card
// minidriver, so the key is reachable through the Microsoft Smart Card KSP.
// Everything goes through syscall; there is no cgo.

var (
	ncrypt                = windows.NewLazySystemDLL("ncrypt.dll")
	procNCryptSignHash    = ncrypt.NewProc("NCryptSignHash")
	procNCryptFreeObject  = ncrypt.NewProc("NCryptFreeObject")
	procNCryptSetProperty = ncrypt.NewProc("NCryptSetProperty")
)

const (
	bcryptPadPKCS1 = 0x00000002
	ncryptSilent   = 0x00000040
)

// bcryptPKCS1PaddingInfo mirrors BCRYPT_PKCS1_PADDING_INFO.
type bcryptPKCS1PaddingInfo struct {
	AlgID *uint16
}

// ncryptKey is the tokenKey of an NCrypt handle. tokenSigner serialises the
// calls and decides what a failure means.
type ncryptKey struct {
	ctx     *windows.CertContext
	key     windows.Handle
	freeKey bool
	cert    *x509.Certificate
	silent  bool
}

// OpenWindowsStore selects a certificate by thumbprint or subject from the
// configured store and acquires its NCrypt private key handle. By subject, it
// takes the currently valid match that expires last, or, when none is valid, the
// match that expires last, for the signing code to refuse. A thumbprint is taken
// whatever its validity.
func OpenWindowsStore(cfg Config) (Signer, error) {
	best, bestCert, err := findStoreCert(cfg)
	if err != nil {
		return nil, err
	}
	var (
		key     windows.Handle
		spec    uint32
		freeKey bool
	)
	flags := uint32(windows.CRYPT_ACQUIRE_ONLY_NCRYPT_KEY_FLAG | windows.CRYPT_ACQUIRE_CACHE_FLAG)
	if cfg.PIN != "" {
		flags |= windows.CRYPT_ACQUIRE_SILENT_FLAG
	}
	err = windows.CryptAcquireCertificatePrivateKey(best, flags, nil, &key, &spec, &freeKey)
	if err != nil {
		windows.CertFreeCertificateContext(best)
		var errno syscall.Errno
		if errors.As(err, &errno) {
			err = statusError{"CryptAcquireCertificatePrivateKey", uint32(errno)}
		}
		return nil, fmt.Errorf("acquire private key (is the token inserted?): %w", err)
	}
	if spec != windows.CERT_NCRYPT_KEY_SPEC {
		windows.CertFreeCertificateContext(best)
		return nil, errors.New("the certificate key is not a CNG key")
	}
	k := &ncryptKey{ctx: best, key: key, freeKey: freeKey, cert: bestCert, silent: cfg.PIN != ""}
	return &tokenSigner{cert: bestCert, key: k, pin: cfg.PIN}, nil
}

// WindowsStoreCertificate returns the selected certificate without touching
// its private key (no token or PIN needed), e.g. for expiry checks.
func WindowsStoreCertificate(cfg Config) (*x509.Certificate, error) {
	ctx, cert, err := findStoreCert(cfg)
	if err != nil {
		return nil, err
	}
	windows.CertFreeCertificateContext(ctx)
	return cert, nil
}

func findStoreCert(cfg Config) (*windows.CertContext, *x509.Certificate, error) {
	storeName := cfg.Store
	if storeName == "" {
		storeName = "MY"
	}
	flags := uint32(windows.CERT_SYSTEM_STORE_CURRENT_USER | windows.CERT_STORE_READONLY_FLAG)
	if cfg.LocalMachine {
		flags = windows.CERT_SYSTEM_STORE_LOCAL_MACHINE | windows.CERT_STORE_READONLY_FLAG
	}
	name, err := windows.UTF16PtrFromString(storeName)
	if err != nil {
		return nil, nil, err
	}
	store, err := windows.CertOpenStore(windows.CERT_STORE_PROV_SYSTEM, 0, 0, flags, uintptr(unsafe.Pointer(name)))
	if err != nil {
		return nil, nil, fmt.Errorf("open certificate store %s: %w", storeName, err)
	}
	defer windows.CertCloseStore(store, 0)

	thumb := normalizeThumbprint(cfg.Thumbprint)
	subj := strings.ToLower(strings.TrimSpace(cfg.Subject))
	if thumb == "" && subj == "" {
		return nil, nil, errors.New("set a certificate thumbprint or subject")
	}
	var (
		matches []*windows.CertContext
		certs   []*x509.Certificate // parallel to matches
		prev    *windows.CertContext
	)
	for {
		cur, err := windows.CertEnumCertificatesInStore(store, prev)
		if err != nil || cur == nil {
			break
		}
		prev = cur
		der := unsafe.Slice(cur.EncodedCert, cur.Length)
		c, perr := x509.ParseCertificate(append([]byte(nil), der...))
		if perr != nil {
			continue
		}
		match := false
		if thumb != "" {
			match = Thumbprint(c) == thumb
		} else {
			match = strings.Contains(strings.ToLower(c.Subject.String()), subj)
		}
		if match {
			matches = append(matches, windows.CertDuplicateCertificateContext(cur))
			certs = append(certs, c)
		}
	}
	// A thumbprint names one certificate, taken whatever its validity.
	best, err := 0, error(nil)
	switch {
	case thumb == "":
		best, err = pickBySubject(certs, time.Now())
	case len(certs) == 0:
		err = errNoCertificate
	}
	for i, m := range matches {
		if err != nil || i != best {
			windows.CertFreeCertificateContext(m)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	return matches[best], certs[best], nil
}

func (w *ncryptKey) close() {
	if w.key != 0 && w.freeKey {
		procNCryptFreeObject.Call(uintptr(w.key))
	}
	w.key = 0
	if w.ctx != nil {
		windows.CertFreeCertificateContext(w.ctx)
		w.ctx = nil
	}
}

func (w *ncryptKey) setPIN(value string) error {
	prop, _ := windows.UTF16PtrFromString("SmartCardPin")
	pin, err := windows.UTF16FromString(value)
	if err != nil {
		return fmt.Errorf("set token PIN: %w", err)
	}
	r, _, _ := procNCryptSetProperty.Call(uintptr(w.key), uintptr(unsafe.Pointer(prop)),
		uintptr(unsafe.Pointer(&pin[0])), uintptr(len(pin)*2), 0)
	if r != 0 {
		return statusError{"set token PIN: NCryptSetProperty", uint32(r)}
	}
	return nil
}

func (w *ncryptKey) sign(digest []byte, h crypto.Hash) ([]byte, error) {
	var (
		padding unsafe.Pointer
		flags   uintptr
	)
	_, isRSA := w.cert.PublicKey.(*rsa.PublicKey)
	if isRSA {
		alg, err := cngHashName(h)
		if err != nil {
			return nil, err
		}
		info := &bcryptPKCS1PaddingInfo{AlgID: alg}
		padding = unsafe.Pointer(info)
		flags = bcryptPadPKCS1
	}
	if w.silent {
		flags |= ncryptSilent
	}
	var size uint32
	r, _, _ := procNCryptSignHash.Call(uintptr(w.key), uintptr(padding), uintptr(unsafe.Pointer(&digest[0])), uintptr(len(digest)),
		0, 0, uintptr(unsafe.Pointer(&size)), flags)
	if r != 0 {
		return nil, statusError{"NCryptSignHash (size)", uint32(r)}
	}
	sig := make([]byte, size)
	r, _, _ = procNCryptSignHash.Call(uintptr(w.key), uintptr(padding), uintptr(unsafe.Pointer(&digest[0])), uintptr(len(digest)),
		uintptr(unsafe.Pointer(&sig[0])), uintptr(size), uintptr(unsafe.Pointer(&size)), flags)
	if r != 0 {
		return nil, statusError{"NCryptSignHash", uint32(r)}
	}
	sig = sig[:size]
	if _, ok := w.cert.PublicKey.(*ecdsa.PublicKey); ok {
		// CNG returns r||s; CMS wants an ASN.1 SEQUENCE { r, s }.
		half := len(sig) / 2
		return asn1.Marshal(struct{ R, S *big.Int }{new(big.Int).SetBytes(sig[:half]), new(big.Int).SetBytes(sig[half:])})
	}
	return sig, nil
}

func cngHashName(h crypto.Hash) (*uint16, error) {
	switch h {
	case crypto.SHA256:
		return windows.UTF16PtrFromString("SHA256")
	case crypto.SHA384:
		return windows.UTF16PtrFromString("SHA384")
	case crypto.SHA512:
		return windows.UTF16PtrFromString("SHA512")
	case crypto.SHA1:
		return windows.UTF16PtrFromString("SHA1")
	}
	return nil, fmt.Errorf("unsupported hash %v", h)
}

// ListWindowsCertificates lists the certificates in the MY store (current user
// or local machine) for the settings UI.
func ListWindowsCertificates(localMachine bool) ([]Info, error) {
	flags := uint32(windows.CERT_SYSTEM_STORE_CURRENT_USER | windows.CERT_STORE_READONLY_FLAG)
	if localMachine {
		flags = windows.CERT_SYSTEM_STORE_LOCAL_MACHINE | windows.CERT_STORE_READONLY_FLAG
	}
	name, _ := windows.UTF16PtrFromString("MY")
	store, err := windows.CertOpenStore(windows.CERT_STORE_PROV_SYSTEM, 0, 0, flags, uintptr(unsafe.Pointer(name)))
	if err != nil {
		return nil, err
	}
	defer windows.CertCloseStore(store, 0)
	out := []Info{}
	var prev *windows.CertContext
	for {
		cur, err := windows.CertEnumCertificatesInStore(store, prev)
		if err != nil || cur == nil {
			break
		}
		prev = cur
		der := unsafe.Slice(cur.EncodedCert, cur.Length)
		if c, err := x509.ParseCertificate(append([]byte(nil), der...)); err == nil {
			out = append(out, Describe(c))
		}
	}
	return out, nil
}

func normalizeThumbprint(s string) string {
	s = strings.ToUpper(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= '0' && r <= '9') || (r >= 'A' && r <= 'F') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

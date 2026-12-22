package signer

import (
	"crypto"
	"crypto/sha1"
	"fmt"
	"os"

	pkcs12 "software.sslmate.com/src/go-pkcs12"
)

// OpenPKCS12File loads a .pfx/.p12 file from disk.
func OpenPKCS12File(path, password string) (Signer, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read certificate file: %w", err)
	}
	return LoadPKCS12(b, password)
}

// LoadPKCS12 decodes a PKCS#12 bundle (legacy 3DES/RC2 and modern AES/PBES2
// encodings) holding one private key and its certificate. CA certificates in
// the bundle are accepted and ignored: a signature carries the signer's only.
func LoadPKCS12(data []byte, password string) (Signer, error) {
	key, cert, _, err := pkcs12.DecodeChain(data, password)
	if err != nil {
		return nil, fmt.Errorf("decode PKCS#12: %w", err)
	}
	ks, ok := key.(crypto.Signer)
	if !ok {
		return nil, fmt.Errorf("PKCS#12 key type %T cannot sign", key)
	}
	return FromKey(ks, cert)
}

func sha1Sum(b []byte) [20]byte { return sha1.Sum(b) }

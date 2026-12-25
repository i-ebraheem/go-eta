// Package cades builds and verifies the detached CAdES-BES signature ETA
// requires. It matches the signed sample in the official SDK; it has not been
// confirmed against the real ETA.
package cades

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"time"

	"github.com/i-ebraheem/go-eta/signer"
)

// CMS / CAdES object identifiers.
var (
	oidSignedData           = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}
	oidData                 = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidDigestedData         = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 5}
	oidAttrContentType      = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 3}
	oidAttrMessageDigest    = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 4}
	oidAttrSigningTime      = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 5}
	oidAttrSigningCertV2    = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 16, 2, 47}
	oidSHA256               = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
	oidRSAEncryption        = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 1}
	oidSHA256WithRSA        = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 11}
	oidECDSAWithSHA256      = asn1.ObjectIdentifier{1, 2, 840, 10045, 4, 3, 2}
	asn1Null                = asn1.RawValue{Tag: asn1.TagNull}
	errUnsupportedPublicKey = errors.New("unsupported public key type")
)

// SignedContentType is the eContentType of the CMS structure. The ETA
// reference signer (.NET SignedCms in the official SDK sample) uses
// id-digestedData (1.2.840.113549.1.7.5) for the detached content, and the
// content-type signed attribute carries the same value.
func SignedContentType() asn1.ObjectIdentifier { return slices.Clone(oidDigestedData) }

type algorithmIdentifier struct {
	Algorithm  asn1.ObjectIdentifier
	Parameters asn1.RawValue `asn1:"optional"`
}

type issuerAndSerial struct {
	Issuer asn1.RawValue
	Serial *big.Int
}

type attribute struct {
	Type   asn1.ObjectIdentifier
	Values asn1.RawValue
}

type encapContentInfo struct {
	ContentType asn1.ObjectIdentifier
}

type signerInfo struct {
	Version            int
	SID                issuerAndSerial
	DigestAlgorithm    algorithmIdentifier
	SignedAttrs        asn1.RawValue
	SignatureAlgorithm algorithmIdentifier
	Signature          []byte
}

type signedData struct {
	Version          int
	DigestAlgorithms []algorithmIdentifier `asn1:"set"`
	EncapContentInfo encapContentInfo
	Certificates     asn1.RawValue `asn1:"optional,tag:0"`
	SignerInfos      []signerInfo  `asn1:"set"`
}

type contentInfo struct {
	ContentType asn1.ObjectIdentifier
	Content     asn1.RawValue // [0] EXPLICIT, built by hand
}

// ESS signing-certificate-v2 (RFC 5035).
type essCertIDv2 struct {
	// hashAlgorithm DEFAULT sha256 is omitted in DER when it is SHA-256.
	CertHash     []byte
	IssuerSerial issuerSerial
}

type issuerSerial struct {
	Issuer []asn1.RawValue // GeneralNames with one directoryName [4]
	Serial *big.Int
}

type signingCertificateV2 struct {
	Certs []essCertIDv2
}

// Option changes what Sign writes.
type Option func(*options)

type options struct{ sha256WithRSA bool }

// WithSHA256WithRSA names the signature algorithm of an RSA key
// sha256WithRSAEncryption (1.2.840.113549.1.1.11), as ITIDA's "Digital
// Signature Format for E-Invoice" v1.1 does. The default is rsaEncryption
// (1.2.840.113549.1.1.1), as in ETA's signed sample. The signature itself is
// the same.
func WithSHA256WithRSA() Option { return func(o *options) { o.sha256WithRSA = true } }

// Sign builds a detached CAdES-BES CMS SignedData over data (the
// serialized document bytes) and returns its DER encoding.
//
// Signed attributes: content-type, signing-time, message-digest (SHA-256 of
// data) and signing-certificate-v2 (SHA-256 of the signing certificate with
// its issuer and serial). The signer signs SHA-256 of the DER SET of those
// attributes. The only certificate embedded is the signer's.
func Sign(ctx context.Context, s signer.Signer, data []byte, now time.Time, opts ...Option) ([]byte, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	cert := s.Certificate()
	if cert == nil {
		return nil, errors.New("signer has no certificate")
	}
	msgDigest := sha256.Sum256(data)
	certHash := sha256.Sum256(cert.Raw)

	sha256Alg := algorithmIdentifier{Algorithm: oidSHA256}
	sigAlg, err := signatureAlgorithm(cert, o)
	if err != nil {
		return nil, err
	}

	dirName, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 4, IsCompound: true, Bytes: cert.RawIssuer})
	if err != nil {
		return nil, err
	}
	scv2, err := asn1.Marshal(signingCertificateV2{Certs: []essCertIDv2{{
		CertHash:     certHash[:],
		IssuerSerial: issuerSerial{Issuer: []asn1.RawValue{{FullBytes: dirName}}, Serial: cert.SerialNumber},
	}}})
	if err != nil {
		return nil, err
	}

	attrs := []struct {
		oid asn1.ObjectIdentifier
		val any
	}{
		{oidAttrContentType, oidDigestedData},
		{oidAttrSigningTime, now.UTC().Truncate(time.Second)},
		{oidAttrMessageDigest, msgDigest[:]},
		{oidAttrSigningCertV2, asn1.RawValue{FullBytes: scv2}},
	}
	var encoded [][]byte
	for _, a := range attrs {
		v, err := asn1.Marshal(a.val)
		if err != nil {
			return nil, err
		}
		b, err := asn1.Marshal(attribute{Type: a.oid, Values: asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSet, IsCompound: true, Bytes: v}})
		if err != nil {
			return nil, err
		}
		encoded = append(encoded, b)
	}
	// DER SET OF: elements sorted by their encodings.
	sort.Slice(encoded, func(i, j int) bool { return bytes.Compare(encoded[i], encoded[j]) < 0 })
	attrContent := bytes.Join(encoded, nil)

	// The signature covers the attributes encoded as a universal SET.
	setDER, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSet, IsCompound: true, Bytes: attrContent})
	if err != nil {
		return nil, err
	}
	toSign := sha256.Sum256(setDER)
	sig, err := s.SignDigest(ctx, toSign[:], crypto.SHA256)
	if err != nil {
		return nil, fmt.Errorf("sign: %w", err)
	}
	if err := signer.Verify(cert, toSign[:], crypto.SHA256, sig); err != nil {
		return nil, fmt.Errorf("signature does not verify against the certificate: %w", err)
	}

	version := 1
	if !oidDigestedData.Equal(oidData) {
		version = 3 // RFC 5652 §5.1: eContentType other than id-data
	}
	sd := signedData{
		Version:          version,
		DigestAlgorithms: []algorithmIdentifier{sha256Alg},
		EncapContentInfo: encapContentInfo{ContentType: oidDigestedData},
		Certificates:     asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: cert.Raw},
		SignerInfos: []signerInfo{{
			Version:            1,
			SID:                issuerAndSerial{Issuer: asn1.RawValue{FullBytes: cert.RawIssuer}, Serial: cert.SerialNumber},
			DigestAlgorithm:    sha256Alg,
			SignedAttrs:        asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: attrContent},
			SignatureAlgorithm: sigAlg,
			Signature:          sig,
		}},
	}
	sdDER, err := asn1.Marshal(sd)
	if err != nil {
		return nil, err
	}
	return asn1.Marshal(contentInfo{ContentType: oidSignedData, Content: asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: sdDER}})
}

// SignBase64 returns the base64 (standard encoding) CMS value used in
// the document's signatures array.
func SignBase64(ctx context.Context, s signer.Signer, data []byte, now time.Time, opts ...Option) (string, error) {
	der, err := Sign(ctx, s, data, now, opts...)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(der), nil
}

func signatureAlgorithm(cert *x509.Certificate, o options) (algorithmIdentifier, error) {
	switch cert.PublicKey.(type) {
	case *rsa.PublicKey:
		if o.sha256WithRSA {
			return algorithmIdentifier{Algorithm: oidSHA256WithRSA, Parameters: asn1Null}, nil
		}
		return algorithmIdentifier{Algorithm: oidRSAEncryption, Parameters: asn1Null}, nil
	case *ecdsa.PublicKey:
		return algorithmIdentifier{Algorithm: oidECDSAWithSHA256}, nil
	}
	return algorithmIdentifier{}, errUnsupportedPublicKey
}

// ParsedSignature is what Verify extracts from a CMS signature.
type ParsedSignature struct {
	Certificate *x509.Certificate
	// SignatureAlgorithm is rsaEncryption or sha256WithRSAEncryption for an
	// RSA key, ecdsa-with-SHA256 for an ECDSA one.
	SignatureAlgorithm asn1.ObjectIdentifier
	ContentType        asn1.ObjectIdentifier
	MessageDigest      []byte
	SigningTime        time.Time
	CertHash           []byte // from signing-certificate-v2
}

// Verify parses a detached CMS produced by Sign, checks the
// message digest against data, the signing-certificate-v2 hash against the
// embedded certificate, and the signature over the signed attributes. It does
// not judge the certificate's validity period or issuer.
func Verify(der, data []byte) (*ParsedSignature, error) {
	var ci contentInfo
	switch rest, err := asn1.Unmarshal(der, &ci); {
	case err != nil:
		return nil, fmt.Errorf("content info: %w", err)
	case len(rest) > 0:
		return nil, errors.New("content info: trailing data")
	}
	if !ci.ContentType.Equal(oidSignedData) {
		return nil, errors.New("not signed-data")
	}
	var sd signedData
	if _, err := asn1.Unmarshal(ci.Content.Bytes, &sd); err != nil {
		return nil, fmt.Errorf("signed data: %w", err)
	}
	if len(sd.SignerInfos) != 1 {
		return nil, errors.New("expected exactly one signer")
	}
	certs, err := x509.ParseCertificates(sd.Certificates.Bytes)
	if err != nil {
		return nil, fmt.Errorf("certificates: %w", err)
	}
	if len(certs) == 0 {
		return nil, errors.New("certificates: none included")
	}
	si := sd.SignerInfos[0]
	var cert *x509.Certificate
	for _, c := range certs {
		if c.SerialNumber.Cmp(si.SID.Serial) == 0 && bytes.Equal(c.RawIssuer, si.SID.Issuer.FullBytes) {
			cert = c
		}
	}
	if cert == nil {
		return nil, errors.New("signer certificate not included")
	}
	alg := si.SignatureAlgorithm.Algorithm
	switch cert.PublicKey.(type) {
	case *rsa.PublicKey:
		if !alg.Equal(oidRSAEncryption) && !alg.Equal(oidSHA256WithRSA) {
			return nil, fmt.Errorf("unsupported signature algorithm %v", alg)
		}
	case *ecdsa.PublicKey:
		if !alg.Equal(oidECDSAWithSHA256) {
			return nil, fmt.Errorf("unsupported signature algorithm %v", alg)
		}
	default:
		return nil, errUnsupportedPublicKey
	}
	out := &ParsedSignature{Certificate: cert, SignatureAlgorithm: alg}
	rest := si.SignedAttrs.Bytes
	for len(rest) > 0 {
		var a attribute
		var err error
		rest, err = asn1.Unmarshal(rest, &a)
		if err != nil {
			return nil, err
		}
		switch {
		case a.Type.Equal(oidAttrContentType):
			_, err = asn1.Unmarshal(a.Values.Bytes, &out.ContentType)
		case a.Type.Equal(oidAttrMessageDigest):
			_, err = asn1.Unmarshal(a.Values.Bytes, &out.MessageDigest)
		case a.Type.Equal(oidAttrSigningTime):
			_, err = asn1.Unmarshal(a.Values.Bytes, &out.SigningTime)
		case a.Type.Equal(oidAttrSigningCertV2):
			var v signingCertificateV2
			if _, err = asn1.Unmarshal(a.Values.Bytes, &v); err == nil && len(v.Certs) > 0 {
				out.CertHash = v.Certs[0].CertHash
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if !out.ContentType.Equal(sd.EncapContentInfo.ContentType) {
		return nil, errors.New("content-type attribute does not match eContentType")
	}
	md := sha256.Sum256(data)
	if !bytes.Equal(md[:], out.MessageDigest) {
		return nil, errors.New("message digest mismatch")
	}
	ch := sha256.Sum256(cert.Raw)
	if !bytes.Equal(ch[:], out.CertHash) {
		return nil, errors.New("signing-certificate-v2 hash mismatch")
	}
	setDER, _ := asn1.Marshal(asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSet, IsCompound: true, Bytes: si.SignedAttrs.Bytes})
	h := sha256.Sum256(setDER)
	if err := signer.Verify(cert, h[:], crypto.SHA256, si.Signature); err != nil {
		return nil, fmt.Errorf("signature: %w", err)
	}
	return out, nil
}

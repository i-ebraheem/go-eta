# cades

## Overview
Builds and verifies the detached CAdES-BES signature (a CMS SignedData) that goes on a document. The key stays behind a [signer](../signer/CLAUDE.md) `Signer`; this package only builds the structure around it. It matches the signed sample in the official SDK and has not been confirmed against the real ETA. All code is in `cades.go`.

## Interface
- `Sign(ctx, s, data, now, opts...) ([]byte, error)`: DER signature over `data`, the serialized document bytes (`eta.Serialize` in the [root package](../CLAUDE.md)), not the raw JSON [cades.go:Sign].
- `SignBase64(...)`: the same as standard base64, the value for a document's `signatures` array [cades.go:SignBase64].
- `Option`, `WithSHA256WithRSA()`: names an RSA signature `sha256WithRSAEncryption` (as ITIDA's format document does) instead of the default `rsaEncryption` (as ETA's signed sample does). The signature bytes are the same [cades.go:WithSHA256WithRSA].
- `Verify(der, data) (*ParsedSignature, error)`: parses a signature made by `Sign` and checks it [cades.go:Verify].
- `ParsedSignature`: certificate, signature algorithm, content type, message digest, signing time, certificate hash [cades.go:ParsedSignature].
- `SignedContentType()`: the eContentType OID, returned as a copy [cades.go:SignedContentType].

Used by [invoice](../invoice/CLAUDE.md) to sign and by [etatest](../etatest/CLAUDE.md) to check.

## Invariants
- eContentType and the content-type signed attribute are both `id-digestedData` (not `id-data`), following the SDK's .NET sample; `SignedData.version` is therefore 3 [cades.go:SignedContentType, cades.go:Sign].
- Signed attributes are exactly content-type, signing-time (UTC, whole seconds), message-digest (SHA-256 of `data`) and signing-certificate-v2 [cades.go:Sign].
- The attributes are sorted by their encodings (DER `SET OF`). The signature covers SHA-256 of them encoded as a universal SET, while `SignerInfo` carries the same bytes under tag `[0]`. Keep the two in step [cades.go:Sign, cades.go:Verify].
- Only the signer's certificate is embedded, even when the key file holds a chain [cades.go:Sign].
- RSA and ECDSA keys only [cades.go:signatureAlgorithm].
- `Sign` verifies the signer's output against its certificate before returning, so a mismatched key and certificate is an error [cades.go:Sign].
- `Verify` requires exactly one signer with its certificate included, no trailing data after the outer structure, and matching content type, message digest, certificate hash and signature. It does not judge the certificate's validity period or issuer, and does not check that the content type is `id-digestedData` or that signing-time is present [cades.go:Verify].
- The hand-written ASN.1 structs define the wire format; a field or tag change alters the signature's bytes [cades.go:signedData, cades.go:signerInfo].

## Side Effects
- `Sign` calls `Signer.SignDigest` once, with the context; for a token or certificate store key that uses the device [cades.go:Sign].
- No network, disk or package state. The time comes from the `now` argument [cades.go:Sign].

## Verification
- Run: `go test ./cades/...`
- One test reads the SDK's signed sample from `../testdata/one-doc-I.json`. OpenSSL cross-checks run only when `openssl` is installed.

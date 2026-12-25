# signer

## Overview

Private-key operations for signing ETA e-invoices. A `Signer` exposes its certificate and signs a digest the caller computed. [cades](../cades/CLAUDE.md) builds the CMS (CAdES-BES) structure around it, and [invoice](../invoice/CLAUDE.md) takes a `Signer` to sign documents. Module overview: [../CLAUDE.md](../CLAUDE.md).

Two backends, both pure Go (no cgo): a PKCS#12 file or bytes, and a key on a token or smart card reached through the Windows certificate store (CNG/NCrypt).

## PIN rules (read before changing anything)

A hardware token **locks after a few wrong PINs**. Keep all of these:

- A `tokenSigner` that sees `ErrPIN` or `ErrPINBlocked` latches: every later call returns that error without touching the key [token.go:tokenSigner.failed, SignDigest].
- With a PIN supplied, any other failure of `setPIN` or `sign` is also wrapped as `ErrPIN` and latched, because it may have been the PIN. Only `ErrNoToken` and `ErrCancelled` are exempt [token.go:tokenSigner.failed].
- Caller mistakes (closed signer, ended context, unsupported hash, wrong digest length) are rejected before the key is used, so they never count against the PIN. Keep new checks above `setPIN` [token.go:tokenSigner.SignDigest].
- An accepted PIN is set once per signer, and the mutex serialises calls, so concurrent callers cannot spend several tries [token.go:tokenSigner.SignDigest].
- The latch belongs to one signer. Reopening with the same wrong PIN costs another try: keep the PIN in memory only, and clear a stored one after `ErrPIN` [signer.go:Config].
- With a PIN, key acquisition and signing are silent (no dialog). Without one, the token middleware may prompt [winstore_windows.go:OpenWindowsStore, ncryptKey.sign].
- Never add an automatic retry around signing, or a test that tries a PIN on a real token.

## Interface

- `Signer`: `Certificate()`, `SignDigest(ctx, digest, hash)`, `Close()` (safe to repeat). RSA gives PKCS#1 v1.5; ECDSA gives ASN.1 (r, s) [signer.go:Signer].
- `Config`, `KindPKCS12`, `KindWindowsStore`, `Open(cfg)`. `PFXData` wins over `PFXPath`; an empty kind is `ErrNotConfigured` [signer.go:Open].
- `LoadPKCS12`, `OpenPKCS12File`: one private key and its certificate, which must come first in the bundle; later certificates are ignored [pkcs12.go:LoadPKCS12].
- `FromKey(key, cert)`: wraps an in-memory `crypto.Signer`; the public keys must match [signer.go:FromKey].
- `OpenWindowsStore`, `WindowsStoreCertificate`, `ListWindowsCertificates(localMachine)` (lists the `MY` store only). Off Windows they return `ErrUnsupported` [winstore_windows.go, winstore_other.go].
- `PeekCertificate(cfg)`: the certificate for display and expiry checks. A Windows store certificate is read without touching its key; PKCS#12 is opened with its password [signer.go:PeekCertificate].
- `Test(ctx, s)`: signs a random digest and verifies it. On a token this uses the key and the PIN [signer.go:Test].
- `Verify`, `Describe` / `Info`, `Thumbprint` (uppercase hex SHA-1 of the DER) [signer.go].
- Token errors, matched with `errors.Is`: `ErrPIN`, `ErrPINBlocked`, `ErrNoToken`, `ErrCancelled` [signer.go, token.go:statusSentinel].

## Invariants

- `Config` secrets (`PFXData`, `Password`, `PIN`) are tagged `json:"-"`. A new secret field needs the same tag [signer.go:Config].
- Store selection: a thumbprint takes precedence over the subject and is taken whatever its validity. Only a thumbprint's hex digits count; one without any falls back to the subject. A subject is a case-insensitive substring; the currently valid match that expires last wins, else the one that expires last [winstore_windows.go:findStoreCert, select.go:pickBySubject].
- The store defaults to `MY` of the current user and is opened read-only [winstore_windows.go:findStoreCert].
- Only CNG keys are supported [winstore_windows.go:OpenWindowsStore].
- A token signer accepts SHA-1, SHA-256, SHA-384 and SHA-512 [token.go:tokenSigner.SignDigest].
- CNG returns ECDSA signatures as r||s; they are re-encoded to ASN.1 [winstore_windows.go:ncryptKey.sign].
- Keep the latch and status mapping in `token.go`, which has no build tag, so they are tested on every platform. The status values are written as numbers because `x/sys/windows` only builds for Windows [token.go:tokenKey, statusSentinel].
- `ncryptKey` does no locking and no error policy; `tokenSigner` does both [winstore_windows.go:ncryptKey].
- Every certificate context and owned key handle must be freed, on error paths too [winstore_windows.go:findStoreCert, OpenWindowsStore, ncryptKey.close].
- The root, `queue` and `receipt` packages must not depend on this package [../deps_test.go:TestLightDependencies].

## Side effects

- `OpenPKCS12File` reads the file [pkcs12.go:OpenPKCS12File].
- Windows: reads the certificate store, acquires a key handle, sets the PIN on the key and signs on the token; signing may show a PIN dialog [winstore_windows.go].
- A token signer checks the context once, after taking its lock; an in-memory signer ignores it. A call already in the token or a PIN dialog is not interrupted, and it holds the signer's mutex, so `Close` waits too [token.go:tokenSigner.SignDigest, Close].
- `Close` frees the Windows handles. It does nothing for an in-memory key [token.go:tokenSigner.Close, signer.go:keySigner.Close].

## Verification

From the module root:

- `go test ./signer/...`
- `GOOS=windows go vet ./signer/...`

The Windows store code is only vetted and built on Linux, not run. The tests drive `tokenSigner` with a fake key [token_test.go:countingKey].

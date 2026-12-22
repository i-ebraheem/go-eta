package signer

// The signer of a key on a token, without the system calls, so that what a
// failure costs is tested on every platform.

import (
	"context"
	"crypto"
	"crypto/x509"
	"errors"
	"fmt"
	"sync"
)

// statusError is a failed Windows call. It matches ErrPIN, ErrPINBlocked,
// ErrNoToken or ErrCancelled when the status says which.
type statusError struct {
	op     string
	status uint32
}

func (e statusError) Error() string { return fmt.Sprintf("%s status 0x%08X", e.op, e.status) }

func (e statusError) Is(target error) bool {
	sentinel := statusSentinel(e.status)
	return sentinel != nil && target == sentinel
}

// statusSentinel maps the values of winerror.h, named as in
// golang.org/x/sys/windows, which only builds for Windows.
func statusSentinel(status uint32) error {
	switch status {
	case 0x8010006B, // SCARD_W_WRONG_CHV
		0x8010002A, // SCARD_E_INVALID_CHV
		0x80090033: // NTE_INCORRECT_PASSWORD
		return ErrPIN
	case 0x8010006C: // SCARD_W_CHV_BLOCKED
		return ErrPINBlocked
	case 0x8010000C, // SCARD_E_NO_SMARTCARD
		0x80100069, // SCARD_W_REMOVED_CARD
		0x8010002E, // SCARD_E_NO_READERS_AVAILABLE
		0x80100017, // SCARD_E_READER_UNAVAILABLE
		0x8010001D, // SCARD_E_NO_SERVICE
		0x8010001E, // SCARD_E_SERVICE_STOPPED
		0x80090035: // NTE_DEVICE_NOT_FOUND
		return ErrNoToken
	case 0x8010006E, // SCARD_W_CANCELLED_BY_USER
		0x80100002, // SCARD_E_CANCELLED
		0x80090036, // NTE_USER_CANCELLED
		0x800704C7, // HRESULT_FROM_WIN32(ERROR_CANCELLED)
		1223:       // ERROR_CANCELLED
		return ErrCancelled
	}
	return nil
}

// tokenKey is a private key on a token.
type tokenKey interface {
	setPIN(pin string) error
	sign(digest []byte, h crypto.Hash) ([]byte, error)
	close()
}

// tokenSigner spends at most one wrong PIN: after a failure that was, or may
// have been, the PIN's, it never touches the key again.
type tokenSigner struct {
	cert *x509.Certificate
	pin  string

	mu      sync.Mutex
	key     tokenKey // nil once closed
	pinSet  bool
	latched error
}

func (s *tokenSigner) Certificate() *x509.Certificate { return s.cert }

func (s *tokenSigner) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.key != nil {
		s.key.close()
		s.key = nil
	}
	return nil
}

func (s *tokenSigner) SignDigest(ctx context.Context, digest []byte, h crypto.Hash) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.latched != nil:
		return nil, s.latched
	case s.key == nil:
		return nil, errors.New("signer is closed")
	case ctx.Err() != nil:
		return nil, ctx.Err()
	}
	// A caller's mistake must not be mistaken for the PIN's.
	switch h {
	case crypto.SHA1, crypto.SHA256, crypto.SHA384, crypto.SHA512:
	default:
		return nil, fmt.Errorf("unsupported hash %v", h)
	}
	if len(digest) != h.Size() {
		return nil, fmt.Errorf("the digest is %d bytes, not the %d of %v", len(digest), h.Size(), h)
	}
	if s.pin != "" && !s.pinSet {
		if err := s.key.setPIN(s.pin); err != nil {
			return nil, s.failed(err)
		}
		s.pinSet = true
	}
	sig, err := s.key.sign(digest, h)
	if err != nil {
		return nil, s.failed(err)
	}
	return sig, nil
}

// failed latches the signer when err is, or may be, about the PIN.
func (s *tokenSigner) failed(err error) error {
	switch {
	case errors.Is(err, ErrPIN) || errors.Is(err, ErrPINBlocked):
		s.latched = err
	case s.pin != "" && !errors.Is(err, ErrNoToken) && !errors.Is(err, ErrCancelled):
		err = fmt.Errorf("%w: %w", ErrPIN, err)
		s.latched = err
	}
	return err
}

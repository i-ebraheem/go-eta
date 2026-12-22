package signer

import (
	"context"
	"crypto"
	"crypto/x509"
	"errors"
	"sync"
	"testing"
)

// countingKey is a token that counts how often its PIN is tried.
type countingKey struct {
	setErr, signErr error
	pins, signs     int
	closed          bool
}

func (k *countingKey) setPIN(string) error { k.pins++; return k.setErr }
func (k *countingKey) sign([]byte, crypto.Hash) ([]byte, error) {
	k.signs++
	return []byte("sig"), k.signErr
}
func (k *countingKey) close() { k.closed = true }

func TestTokenSigner(t *testing.T) {
	status := func(s uint32) error { return statusError{"NCryptSignHash", s} }
	sentinels := []error{ErrPIN, ErrPINBlocked, ErrNoToken, ErrCancelled}
	for _, c := range []struct {
		name  string
		pin   string
		err   error
		want  error // nil: none of the sentinels
		latch bool
	}{
		{"wrong PIN", "1234", status(0x8010006B), ErrPIN, true},
		{"invalid PIN", "1234", status(0x8010002A), ErrPIN, true},
		{"incorrect password", "1234", status(0x80090033), ErrPIN, true},
		{"blocked", "1234", status(0x8010006C), ErrPINBlocked, true},
		{"unknown status after a PIN", "1234", status(0x80090016), ErrPIN, true},
		{"silent context after a PIN", "1234", status(0x80090022), ErrPIN, true},
		{"not a status after a PIN", "1234", errors.New("odd"), ErrPIN, true},
		{"no card", "1234", status(0x8010000C), ErrNoToken, false},
		{"removed", "1234", status(0x80100069), ErrNoToken, false},
		{"cancelled by the user", "1234", status(0x8010006E), ErrCancelled, false},
		{"cancelled", "1234", status(0x800704C7), ErrCancelled, false},
		{"prompted, wrong PIN", "", status(0x8010006B), ErrPIN, true},
		{"prompted, blocked", "", status(0x8010006C), ErrPINBlocked, true},
		{"prompted, unknown status", "", status(0x80090016), nil, false},
	} {
		for _, at := range []string{"set PIN", "sign"} {
			if at == "set PIN" && c.pin == "" {
				continue
			}
			t.Run(c.name+" at "+at, func(t *testing.T) {
				k := &countingKey{}
				if at == "sign" {
					k.signErr = c.err
				} else {
					k.setErr = c.err
				}
				s := &tokenSigner{cert: &x509.Certificate{}, pin: c.pin, key: k}
				var wg sync.WaitGroup
				for range 20 {
					wg.Go(func() {
						_, err := s.SignDigest(context.Background(), make([]byte, 32), crypto.SHA256)
						if !errors.Is(err, c.err) {
							t.Errorf("error %v lost the cause", err)
						}
						for _, sentinel := range sentinels {
							if got := errors.Is(err, sentinel); got != (sentinel == c.want) {
								t.Errorf("%v: errors.Is(%v) = %v", err, sentinel, got)
							}
						}
					})
				}
				wg.Wait()
				tries := k.pins
				if c.pin == "" || at == "sign" {
					tries = k.signs
				}
				want := 20
				// A PIN the token accepted is not set again.
				if c.latch {
					want = 1
				}
				if tries != want {
					t.Errorf("%d tries, want %d", tries, want)
				}
				if at == "set PIN" && k.signs != 0 {
					t.Error("signed without the PIN")
				}
			})
		}
	}
}

func TestTokenSignerCallerMistakes(t *testing.T) {
	k := &countingKey{}
	s := &tokenSigner{cert: &x509.Certificate{}, pin: "1234", key: k}
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	for _, call := range []struct {
		ctx context.Context
		n   int
		h   crypto.Hash
	}{{ended, 32, crypto.SHA256}, {context.Background(), 20, crypto.SHA256}, {context.Background(), 16, crypto.MD5}} {
		if _, err := s.SignDigest(call.ctx, make([]byte, call.n), call.h); err == nil || errors.Is(err, ErrPIN) {
			t.Error(err)
		}
	}
	if k.pins != 0 {
		t.Fatal("the PIN was tried")
	}
	for range 2 {
		if _, err := s.SignDigest(context.Background(), make([]byte, 32), crypto.SHA256); err != nil {
			t.Fatal(err)
		}
	}
	if k.pins != 1 || k.signs != 2 {
		t.Errorf("%d PINs, %d signatures", k.pins, k.signs)
	}
	s.Close()
	s.Close()
	if _, err := s.SignDigest(context.Background(), make([]byte, 32), crypto.SHA256); err == nil || !k.closed {
		t.Error("used after Close")
	}
}

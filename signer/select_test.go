package signer

import (
	"crypto/x509"
	"errors"
	"testing"
	"time"
)

func TestPickBySubject(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	cert := func(from, to int) *x509.Certificate {
		return &x509.Certificate{NotBefore: now.AddDate(0, 0, from), NotAfter: now.AddDate(0, 0, to)}
	}
	current, longer := cert(-300, 30), cert(-10, 300)
	renewal, expired := cert(10, 700), cert(-700, -10)
	for name, c := range map[string]struct {
		certs []*x509.Certificate
		want  *x509.Certificate
	}{
		"renewal not yet valid":  {[]*x509.Certificate{current, renewal}, current},
		"renewal listed first":   {[]*x509.Certificate{renewal, current}, current},
		"expired listed first":   {[]*x509.Certificate{expired, current}, current},
		"latest expiry of valid": {[]*x509.Certificate{current, longer, renewal, expired}, longer},
		"valid from now":         {[]*x509.Certificate{cert(0, 1)}, nil},
	} {
		i, err := pickBySubject(c.certs, now)
		if err != nil || c.want != nil && c.certs[i] != c.want {
			t.Errorf("%s: %d %v", name, i, err)
		}
	}
	// With none valid, the latest expiry wins, so that the caller can say why.
	older := cert(-900, -100)
	for name, c := range map[string]struct {
		certs []*x509.Certificate
		want  *x509.Certificate
	}{
		"all expired":            {[]*x509.Certificate{older, expired}, expired},
		"expired and renewal":    {[]*x509.Certificate{expired, renewal}, renewal},
		"renewal and expired":    {[]*x509.Certificate{renewal, expired}, renewal},
		"only a renewal to come": {[]*x509.Certificate{renewal}, renewal},
	} {
		if i, err := pickBySubject(c.certs, now); err != nil || c.certs[i] != c.want {
			t.Errorf("%s: %d %v", name, i, err)
		}
	}
	if _, err := pickBySubject(nil, now); !errors.Is(err, errNoCertificate) {
		t.Errorf("no match: %v", err)
	}
}

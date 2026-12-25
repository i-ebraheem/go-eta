package signer

import (
	"crypto/x509"
	"errors"
	"time"
)

var errNoCertificate = errors.New("no matching certificate found in the Windows store")

// pickBySubject chooses among the certificates a subject matched: of those valid
// at now, the one that expires last, so that a renewal not valid yet is passed
// over. When none is valid it returns the one that expires last of all, which
// still shows its dates and lets the signing code say why it cannot be used.
func pickBySubject(certs []*x509.Certificate, now time.Time) (int, error) {
	best, latest := -1, -1
	for i, c := range certs {
		if latest < 0 || c.NotAfter.After(certs[latest].NotAfter) {
			latest = i
		}
		if now.Before(c.NotBefore) || now.After(c.NotAfter) {
			continue
		}
		if best < 0 || c.NotAfter.After(certs[best].NotAfter) {
			best = i
		}
	}
	switch {
	case best >= 0:
		return best, nil
	case latest >= 0:
		return latest, nil
	}
	return 0, errNoCertificate
}

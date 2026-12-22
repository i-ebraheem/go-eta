//go:build !windows

package signer

import "crypto/x509"

// OpenWindowsStore is only available on Windows.
func OpenWindowsStore(Config) (Signer, error) { return nil, ErrUnsupported }

// ListWindowsCertificates is only available on Windows.
func ListWindowsCertificates(bool) ([]Info, error) { return nil, ErrUnsupported }

// WindowsStoreCertificate is only available on Windows.
func WindowsStoreCertificate(Config) (*x509.Certificate, error) { return nil, ErrUnsupported }

// Package codes wraps the ETA code management APIs: registering EGS codes,
// following those requests, and searching and updating published codes.
//
// Everything follows the ETA SDK pages and has been tested only against fakes;
// none of it is confirmed against the real ETA. The pages give field tables but
// no sample answers, so the response types in particular are unconfirmed.
//
// ETA publishes these rate limits, per ERP or POS system: SearchMyRequests one
// call every 5 seconds (SearchMyRequestsInterval) and SearchPublished one call
// every 10 seconds (SearchPublishedInterval). No limit is published for the
// other calls here. This package does not enforce them: a caller that pages
// must wait between calls. A faster caller gets a 429 (an *eta.APIError of kind
// eta.KindRateLimited, with RetryAfter).
//
// The SDK's static code lists are in the lists subpackage.
package codes

import (
	"strings"
	"time"
	"unicode"

	"github.com/i-ebraheem/go-eta"
)

// Published rate limits: the least time between two calls.
const (
	SearchMyRequestsInterval = 5 * time.Second
	SearchPublishedInterval  = 10 * time.Second
)

// Type is a code catalog.
type Type string

// Code catalogs.
const (
	EGS Type = "EGS" // taxpayers' own codes
	GS1 Type = "GS1" // GTINs
)

// Codes of the eta.FieldError values returned by this package.
const (
	CodeRequired   = "required"
	CodeInvalid    = "invalid"
	CodeCheckDigit = "check_digit"
)

const egsPrefix = "EG-"

// NewEGSCode builds "EG-<rin>-<internal>" from a 9 digit registration number
// and the taxpayer's own item code. The error is an eta.FieldErrors.
func NewEGSCode(rin, internal string) (string, error) {
	var errs eta.FieldErrors
	if len(rin) != 9 || !digits(rin) {
		errs = append(errs, fieldError("rin", CodeInvalid, "the registration number must be 9 digits"))
	}
	switch {
	case internal == "":
		errs = append(errs, fieldError("internalCode", CodeRequired, "required"))
	case internal != strings.TrimSpace(internal) || strings.IndexFunc(internal, unicode.IsControl) >= 0:
		errs = append(errs, fieldError("internalCode", CodeInvalid, "must not have surrounding spaces or control characters"))
	}
	if len(errs) > 0 {
		return "", errs
	}
	return egsPrefix + rin + "-" + internal, nil
}

// ParseEGSCode splits and validates an EGS code. The internal code may itself
// contain hyphens. The SDK publishes no length limit, so none is checked. The
// error is an eta.FieldErrors.
func ParseEGSCode(code string) (rin, internal string, err error) {
	rest, ok := strings.CutPrefix(code, egsPrefix)
	if ok {
		rin, internal, ok = strings.Cut(rest, "-")
	}
	if !ok {
		return "", "", eta.FieldErrors{fieldError("itemCode", CodeInvalid, "an EGS code has the form EG-<RIN>-<internal code>")}
	}
	if _, err := NewEGSCode(rin, internal); err != nil {
		return "", "", err
	}
	return rin, internal, nil
}

// ValidateGTIN checks a GS1 code: 8, 12, 13 or 14 digits (GTIN-8, -12, -13,
// -14) ending in the right check digit. It does not tell whether the code is
// published by ETA. The error is an eta.FieldErrors.
func ValidateGTIN(gtin string) error {
	switch n := len(gtin); {
	case (n != 8 && n != 12 && n != 13 && n != 14) || !digits(gtin):
		return eta.FieldErrors{fieldError("itemCode", CodeInvalid, "a GTIN is 8, 12, 13 or 14 digits")}
	}
	// From the right, the digits before the check digit weigh 3, 1, 3, ...
	sum := 0
	for i, weight := len(gtin)-2, 3; i >= 0; i, weight = i-1, 4-weight {
		sum += int(gtin[i]-'0') * weight
	}
	if (10-sum%10)%10 != int(gtin[len(gtin)-1]-'0') {
		return eta.FieldErrors{fieldError("itemCode", CodeCheckDigit, "the GTIN check digit is wrong")}
	}
	return nil
}

func digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

func fieldError(field, code, msg string) eta.FieldError {
	return eta.FieldError{Field: field, Code: code, Message: msg}
}

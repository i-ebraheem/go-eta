package eta

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

// FieldError is one problem with a document. Code is stable so applications
// can translate it; Field is a path such as "lines[0].quantity" (for errors
// reported by ETA, whatever target ETA named). Message is English.
type FieldError struct {
	Field   string `json:"field,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
	// MessageAr is ETA's Arabic text, when it sent one.
	MessageAr string `json:"message_ar,omitempty"`
}

// Error implements error.
func (e FieldError) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return e.Field + ": " + e.Message
}

// FieldErrors is every problem found at once.
type FieldErrors []FieldError

// Error implements error, joining the problems.
func (e FieldErrors) Error() string {
	parts := make([]string, len(e))
	for i, f := range e {
		parts[i] = f.Error()
	}
	return strings.Join(parts, "; ")
}

// ErrorKind classifies an APIError. The values are stable.
type ErrorKind string

// Kinds of APIError.
const (
	KindAuth        ErrorKind = "auth"         // credentials or access refused
	KindDuplicate   ErrorKind = "duplicate"    // the same submission was already received
	KindRateLimited ErrorKind = "rate_limited" // 429 or 503
	KindBadRequest  ErrorKind = "bad_request"
	KindTooLarge    ErrorKind = "too_large"
	KindNotFound    ErrorKind = "not_found"
	KindServer      ErrorKind = "server"
	KindOther       ErrorKind = "other"
)

// ErrorDetail is the ETA standard error object (also used for nested details).
type ErrorDetail struct {
	Code    string        `json:"code"`
	Message string        `json:"message"`
	Target  string        `json:"target"`
	Details []ErrorDetail `json:"details,omitempty"`
}

// APIError is a non-2xx response from ETA.
type APIError struct {
	Status     int
	Code       string
	Message    string
	Target     string
	Details    []ErrorDetail
	Body       string // at most the first 4 KB; empty when not read whole
	RetryAfter time.Duration
	Token      bool // answered by the identity service to a token request
	// CorrelationID is ETA's correlationId response header, to quote when
	// asking ETA about a failure.
	CorrelationID string
}

// Error implements error.
func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = strings.TrimSpace(e.Body)
		if len(msg) > 300 {
			msg = strings.ToValidUTF8(msg[:300], "")
		}
	}
	if e.Code != "" {
		return fmt.Sprintf("ETA %d %s: %s", e.Status, e.Code, msg)
	}
	return fmt.Sprintf("ETA %d: %s", e.Status, msg)
}

// Kind classifies the response. The mapping of statuses and codes follows the
// SDK and has not been confirmed against the real ETA.
func (e *APIError) Kind() ErrorKind {
	switch s := e.Status; {
	case e.Code == "DuplicateSubmission" || s == http.StatusUnprocessableEntity && !e.Token:
		return KindDuplicate
	case s == http.StatusTooManyRequests || s == http.StatusServiceUnavailable:
		return KindRateLimited
	case s >= 500 || s == http.StatusRequestTimeout:
		return KindServer
	case s == http.StatusUnauthorized || s == http.StatusForbidden || e.Token && s >= 400:
		return KindAuth
	case s == http.StatusRequestEntityTooLarge || e.Code == "MaximumSizeExceeded":
		return KindTooLarge
	case s == http.StatusBadRequest:
		return KindBadRequest
	case s == http.StatusNotFound:
		return KindNotFound
	}
	return KindOther
}

// Temporary reports whether retrying later may succeed.
func (e *APIError) Temporary() bool {
	switch e.Kind() {
	case KindRateLimited, KindServer, KindDuplicate:
		return true
	}
	return false
}

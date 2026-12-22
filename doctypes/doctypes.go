// Package doctypes reads the document types ETA publishes: their versions,
// JSON schemas and workflow parameters, the time limits for cancelling,
// rejecting and so on. It follows the SDK and has been tested against fakes
// only.
package doctypes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/i-ebraheem/go-eta"
)

const basePath = "/api/v1.0/documenttypes"

// RejectionTimeLimitHours is the one workflow parameter name the SDK gives. It
// gives none for cancellation: read the names from Get.
const RejectionTimeLimitHours = "Rejection time limit in hours"

// Time is a date as ETA writes it, for example "2015-02-13T13:15Z". A value
// without a zone is taken as UTC, and an absent or null one is zero.
type Time struct{ time.Time }

// UnmarshalJSON implements json.Unmarshaler.
func (t *Time) UnmarshalJSON(b []byte) error {
	var s *string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	*t = Time{}
	if s == nil || *s == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04Z07:00", "2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04", time.DateOnly} {
		if v, err := time.Parse(layout, *s); err == nil {
			t.Time = v
			return nil
		}
	}
	return fmt.Errorf("not a date: %q", *s)
}

// DocumentType is a kind of document, such as "i". WorkflowParameters comes
// with Get only.
type DocumentType struct {
	ID                 int64       `json:"id"`
	Name               string      `json:"name"`
	Description        string      `json:"description"`
	ActiveFrom         Time        `json:"activeFrom"`
	ActiveTo           Time        `json:"activeTo"` // zero: no end
	Versions           []Version   `json:"documentTypeVersions"`
	WorkflowParameters []Parameter `json:"workflowParameters"`
}

// Version is a version of a document type.
type Version struct {
	ID            int64      `json:"id"`
	Name          string     `json:"name"` // as sent in documents, e.g. "1.0"
	Description   string     `json:"description"`
	VersionNumber eta.Amount `json:"versionNumber"`
	Status        string     `json:"status"` // published or deactivated
	ActiveFrom    Time       `json:"activeFrom"`
	ActiveTo      Time       `json:"activeTo"`
}

// VersionDetail is a version with its schemas, decoded from Base64.
type VersionDetail struct {
	Version
	TypeName   string `json:"typeName"`
	JSONSchema []byte `json:"jsonSchema"`
	XMLSchema  []byte `json:"xmlSchema"`
}

// Parameter is a workflow parameter and the time it applies.
type Parameter struct {
	ID         int64      `json:"id"`
	Name       string     `json:"parameter"`
	Value      eta.Amount `json:"value"`
	ActiveFrom Time       `json:"activeFrom"`
	ActiveTo   Time       `json:"activeTo"` // zero: no end
}

// ActiveAt says whether the parameter applies at the instant: from ActiveFrom
// up to, but not including, ActiveTo.
func (p Parameter) ActiveAt(at time.Time) bool {
	return !at.Before(p.ActiveFrom.Time) && (p.ActiveTo.IsZero() || at.Before(p.ActiveTo.Time))
}

// ParametersAt returns the parameters that apply at the instant.
func (d *DocumentType) ParametersAt(at time.Time) []Parameter {
	var out []Parameter
	for _, p := range d.WorkflowParameters {
		if p.ActiveAt(at) {
			out = append(out, p)
		}
	}
	return out
}

// ParameterAt returns the named parameter that applies at the instant, and
// false when there is none. The name is compared without regard to case. Of
// several, the one that started last wins.
func (d *DocumentType) ParameterAt(name string, at time.Time) (Parameter, bool) {
	var best Parameter
	found := false
	for _, p := range d.ParametersAt(at) {
		if strings.EqualFold(p.Name, name) && (!found || p.ActiveFrom.After(best.ActiveFrom.Time)) {
			best, found = p, true
		}
	}
	return best, found
}

// list reads the list of types. The SDK says it is "part of a single object
// result" without naming the member; "result" and a bare array are accepted,
// and anything else is an error rather than an empty list.
type list []DocumentType

func (l *list) UnmarshalJSON(b []byte) error {
	if t := bytes.TrimSpace(b); len(t) > 0 && t[0] == '[' {
		return json.Unmarshal(t, (*[]DocumentType)(l))
	}
	var o struct {
		Result *[]DocumentType `json:"result"`
	}
	if err := json.Unmarshal(b, &o); err != nil {
		return err
	}
	if o.Result == nil {
		return errors.New("ETA's answer holds no document type list")
	}
	*l = *o.Result
	return nil
}

// List fetches the document types, deactivated ones included.
func List(ctx context.Context, c *eta.Client) ([]DocumentType, error) {
	var out list
	if err := c.Do(ctx, http.MethodGet, basePath, nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errors.New("ETA's answer holds no document type list")
	}
	return out, nil
}

func typePath(id int64) string { return basePath + "/" + strconv.FormatInt(id, 10) }

// Get fetches one document type with its workflow parameters. id is from List.
func Get(ctx context.Context, c *eta.Client, id int64) (*DocumentType, error) {
	var out DocumentType
	if err := c.Do(ctx, http.MethodGet, typePath(id), nil, &out); err != nil {
		return nil, err
	}
	if out.Name == "" {
		return nil, errors.New("ETA's answer holds no document type")
	}
	return &out, nil
}

// GetVersion fetches one version of a document type with its schemas.
func GetVersion(ctx context.Context, c *eta.Client, id, versionID int64) (*VersionDetail, error) {
	var out VersionDetail
	if err := c.Do(ctx, http.MethodGet, typePath(id)+"/versions/"+strconv.FormatInt(versionID, 10), nil, &out); err != nil {
		return nil, err
	}
	if out.Name == "" {
		return nil, errors.New("ETA's answer holds no document type version")
	}
	return &out, nil
}

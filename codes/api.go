package codes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/i-ebraheem/go-eta"
)

const (
	basePath     = "/api/v1.0/codetypes"
	requestsPath = basePath + "/requests/codes"
)

// NewCode is one EGS code to register, or the new content of a pending
// request. Times are sent in UTC, to the second; a zero ActiveTo is omitted.
type NewCode struct {
	CodeType      Type   // Create only; empty means EGS
	ParentCode    string // GPC level 4 (brick) code
	ItemCode      string // see NewEGSCode
	CodeName      string // English
	CodeNameAr    string
	ActiveFrom    time.Time
	ActiveTo      time.Time // optional
	Description   string    // optional, as are the fields below
	DescriptionAr string
	RequestReason string
	LinkedCode    string // related EGS code
}

type wireCode struct {
	CodeType      Type   `json:"codeType,omitempty"`
	ParentCode    string `json:"parentCode"`
	ItemCode      string `json:"itemCode"`
	CodeName      string `json:"codeName"`
	CodeNameAr    string `json:"codeNameAr"`
	ActiveFrom    string `json:"activeFrom"`
	ActiveTo      string `json:"activeTo,omitempty"`
	Description   string `json:"description,omitempty"`
	DescriptionAr string `json:"descriptionAr,omitempty"`
	RequestReason string `json:"requestReason,omitempty"`
	LinkedCode    string `json:"linkedCode,omitempty"`
}

func (n NewCode) wire() wireCode {
	return wireCode{n.CodeType, n.ParentCode, n.ItemCode, n.CodeName, n.CodeNameAr,
		formatTime(n.ActiveFrom), formatTime(n.ActiveTo), n.Description, n.DescriptionAr,
		n.RequestReason, n.LinkedCode}
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// check appends the problems of n; prefix is "" or "items[i].".
func (n NewCode) check(prefix string, errs eta.FieldErrors) eta.FieldErrors {
	for _, f := range [][2]string{{"parentCode", n.ParentCode}, {"itemCode", n.ItemCode},
		{"codeName", n.CodeName}, {"codeNameAr", n.CodeNameAr}} {
		if strings.TrimSpace(f[1]) == "" {
			errs = append(errs, fieldError(prefix+f[0], CodeRequired, "required"))
		}
	}
	if strings.TrimSpace(n.ItemCode) != "" && (n.CodeType == "" || n.CodeType == EGS) {
		if _, _, err := ParseEGSCode(n.ItemCode); err != nil {
			errs = append(errs, fieldError(prefix+"itemCode", CodeInvalid, "an EGS code has the form EG-<RIN>-<internal code>"))
		}
	}
	switch {
	case n.ActiveFrom.IsZero():
		errs = append(errs, fieldError(prefix+"activeFrom", CodeRequired, "required"))
	case !n.ActiveTo.IsZero() && !n.ActiveTo.After(n.ActiveFrom):
		errs = append(errs, fieldError(prefix+"activeTo", CodeInvalid, "must be after activeFrom"))
	}
	return errs
}

// CreateResult is the answer to Create. ETA documents status 200 but no body,
// so the shapes read here are assumptions; Raw holds the answer as received.
type CreateResult struct {
	PassedCount int // -1 when the answer does not say
	Failed      []ItemFailure
	Raw         json.RawMessage
}

// ItemFailure is an item ETA refused inside a 200 answer, for example because
// the code is already registered or the parent code does not exist.
type ItemFailure struct {
	Index    int    // position in the items given, -1 if unknown
	ItemCode string // empty if unknown
	Error    eta.ErrorDetail
}

// ItemsError reports that a request was answered with 200 but not every item
// was accepted. Items not listed may have been accepted: check before
// resending.
type ItemsError struct{ Failed []ItemFailure }

func (e *ItemsError) Error() string {
	parts := make([]string, len(e.Failed))
	for i, f := range e.Failed {
		msg := f.Error.Message
		if f.Error.Code != "" {
			msg = strings.TrimSpace(f.Error.Code + ": " + msg)
		}
		for _, d := range f.Error.Details {
			msg += "; " + strings.TrimSpace(d.Code+" "+d.Message)
		}
		if f.ItemCode != "" {
			msg = f.ItemCode + ": " + msg
		}
		parts[i] = msg
	}
	return "ETA refused codes: " + strings.Join(parts, " | ")
}

// Create asks to register EGS codes. ETA staff must approve a request before
// its code can be used on documents.
//
// Invalid input is returned as eta.FieldErrors and nothing is sent. When ETA
// refuses items inside a 200 answer, both the result and an *ItemsError are
// returned.
func Create(ctx context.Context, c *eta.Client, items []NewCode) (*CreateResult, error) {
	if len(items) == 0 {
		return nil, eta.FieldErrors{fieldError("items", CodeRequired, "nothing to register")}
	}
	var errs eta.FieldErrors
	req := struct {
		Items []wireCode `json:"items"`
	}{make([]wireCode, len(items))}
	for i, it := range items {
		if it.CodeType == "" {
			it.CodeType = EGS
		}
		if it.CodeType != EGS && it.CodeType != GS1 {
			errs = append(errs, fieldError(fmt.Sprintf("items[%d].codeType", i), CodeInvalid, "must be EGS or GS1"))
		}
		errs = it.check(fmt.Sprintf("items[%d].", i), errs)
		req.Items[i] = it.wire()
	}
	if len(errs) > 0 {
		return nil, errs
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := c.Do(ctx, http.MethodPost, requestsPath, body, &raw); err != nil {
		return nil, err
	}
	res := parseCreate(raw, items)
	if len(res.Failed) > 0 {
		return res, &ItemsError{Failed: res.Failed}
	}
	return res, nil
}

const reusePath = basePath + "/requests/codeusages"

// Reuse asks to use a code that another taxpayer registered.
type Reuse struct {
	CodeType Type   // empty means EGS
	ItemCode string // the code to reuse
	Comment  string
}

// RequestReuse asks ETA to let this taxpayer use existing codes. ETA staff must
// approve a request before the code can be used on documents.
//
// Invalid input is returned as eta.FieldErrors and nothing is sent. As with
// Create, ETA reports refusals (ValidationError: the taxpayer already uses the
// code) inside a 200 answer; both the result and an *ItemsError are then
// returned.
func RequestReuse(ctx context.Context, c *eta.Client, items []Reuse) (*CreateResult, error) {
	if len(items) == 0 {
		return nil, eta.FieldErrors{fieldError("items", CodeRequired, "nothing to request")}
	}
	type wire struct {
		CodeType Type   `json:"codetype"`
		ItemCode string `json:"itemCode"`
		Comment  string `json:"comment"`
	}
	var errs eta.FieldErrors
	req := struct {
		Items []wire `json:"items"`
	}{make([]wire, len(items))}
	asked := make([]NewCode, len(items)) // to name the refused items
	for i, it := range items {
		if it.CodeType == "" {
			it.CodeType = EGS
		}
		if it.CodeType != EGS && it.CodeType != GS1 {
			errs = append(errs, fieldError(fmt.Sprintf("items[%d].codeType", i), CodeInvalid, "must be EGS or GS1"))
		}
		if strings.TrimSpace(it.ItemCode) == "" {
			errs = append(errs, fieldError(fmt.Sprintf("items[%d].itemCode", i), CodeRequired, "required"))
		}
		req.Items[i] = wire{it.CodeType, it.ItemCode, it.Comment}
		asked[i] = NewCode{ItemCode: it.ItemCode}
	}
	if len(errs) > 0 {
		return nil, errs
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := c.Do(ctx, http.MethodPut, reusePath, body, &raw); err != nil {
		return nil, err
	}
	res := parseCreate(raw, asked)
	if len(res.Failed) > 0 {
		return res, &ItemsError{Failed: res.Failed}
	}
	return res, nil
}

// answer covers the failure shapes a 200 answer may take.
type answer struct {
	Passed  *int              `json:"passedItemsCount"`
	Failed  []json.RawMessage `json:"failedItems"`
	Error   json.RawMessage   `json:"error"`
	Code    json.RawMessage   `json:"code"`
	Message string            `json:"message"`
	Target  string            `json:"target"`
	Details []eta.ErrorDetail `json:"details"`
}

// topError returns the standard error object of an answer, wrapped or flat.
func (a *answer) topError() (eta.ErrorDetail, bool) {
	if d, ok := detail(a.Error); ok {
		return d, true
	}
	var code string
	if json.Unmarshal(a.Code, &code) == nil && code != "" && (a.Message != "" || len(a.Details) > 0) {
		return eta.ErrorDetail{Code: code, Message: a.Message, Target: a.Target, Details: a.Details}, true
	}
	return eta.ErrorDetail{}, false
}

// detail reads an error given as an object or as a string.
func detail(raw json.RawMessage) (eta.ErrorDetail, bool) {
	var d eta.ErrorDetail
	if len(raw) == 0 || string(raw) == "null" {
		return d, false
	}
	if json.Unmarshal(raw, &d.Message) == nil {
		return d, d.Message != ""
	}
	if json.Unmarshal(raw, &d) != nil {
		// An error in an unknown shape is still an error.
		return eta.ErrorDetail{Message: string(raw)}, true
	}
	return d, true
}

func parseCreate(raw json.RawMessage, items []NewCode) *CreateResult {
	res := &CreateResult{PassedCount: -1, Raw: raw}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		// A per-item list: only the elements carrying an error failed.
		for i, el := range list {
			var probe struct {
				Error  json.RawMessage   `json:"error"`
				Errors []json.RawMessage `json:"errors"`
			}
			if json.Unmarshal(el, &probe) != nil {
				continue
			}
			if _, bad := detail(probe.Error); bad || len(probe.Errors) > 0 {
				f := parseFailure(el, items)
				if f.Index < 0 && len(list) == len(items) {
					f.Index, f.ItemCode = i, items[i].ItemCode
				}
				res.Failed = append(res.Failed, f)
			}
		}
		return res
	}
	var a answer
	if json.Unmarshal(raw, &a) != nil {
		return res
	}
	if a.Passed != nil {
		res.PassedCount = *a.Passed
	}
	for _, el := range a.Failed {
		res.Failed = append(res.Failed, parseFailure(el, items))
	}
	if len(res.Failed) > 0 {
		return res
	}
	if d, ok := a.topError(); ok {
		f := ItemFailure{Index: -1, Error: d}
		if len(items) == 1 {
			f.Index, f.ItemCode = 0, items[0].ItemCode
		}
		res.Failed = []ItemFailure{f}
	} else if a.Passed != nil && *a.Passed < len(items) {
		res.Failed = []ItemFailure{{Index: -1, Error: eta.ErrorDetail{
			Message: fmt.Sprintf("only %d of %d items were accepted", *a.Passed, len(items))}}}
	}
	return res
}

func parseFailure(raw json.RawMessage, items []NewCode) ItemFailure {
	f := ItemFailure{Index: -1}
	var el struct {
		Index    *int              `json:"index"`
		ItemCode string            `json:"itemCode"`
		Error    json.RawMessage   `json:"error"`
		Errors   []json.RawMessage `json:"errors"`
		Code     string            `json:"code"`
		Message  string            `json:"message"`
	}
	if json.Unmarshal(raw, &el) != nil {
		f.Error, _ = detail(raw)
		return f
	}
	f.ItemCode = el.ItemCode
	var ok bool
	if f.Error, ok = detail(el.Error); !ok {
		f.Error = eta.ErrorDetail{Code: el.Code, Message: el.Message}
	}
	for _, e := range el.Errors {
		if d, ok := detail(e); ok {
			f.Error.Details = append(f.Error.Details, d)
		}
	}
	if f.Error.Message == "" && f.Error.Code == "" && len(f.Error.Details) == 0 {
		f.Error.Message = string(raw)
	}
	switch {
	case el.Index != nil && *el.Index >= 0 && *el.Index < len(items):
		f.Index = *el.Index
		if f.ItemCode == "" {
			f.ItemCode = items[f.Index].ItemCode
		}
	case f.ItemCode != "":
		for i, it := range items {
			if it.ItemCode == f.ItemCode {
				f.Index = i
				break
			}
		}
	}
	return f
}

// put sends an update. A 200 answer holding an error object is returned as an
// *eta.APIError with Status 200.
func put(ctx context.Context, c *eta.Client, path string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if err := c.Do(ctx, http.MethodPut, path, body, &raw); err != nil {
		return err
	}
	var a answer
	if json.Unmarshal(raw, &a) != nil {
		return nil
	}
	if d, ok := a.topError(); ok {
		return &eta.APIError{Status: http.StatusOK, Code: d.Code, Message: d.Message, Target: d.Target, Details: d.Details}
	}
	if len(a.Failed) > 0 {
		f := make([]ItemFailure, len(a.Failed))
		for i, el := range a.Failed {
			f[i] = parseFailure(el, nil)
		}
		return &ItemsError{Failed: f}
	}
	return nil
}

// UpdateRequest replaces the content of a code usage request that is still in
// the Submitted state. n.CodeType is not sent.
func UpdateRequest(ctx context.Context, c *eta.Client, codeUsageRequestID int64, n NewCode) error {
	var errs eta.FieldErrors
	if codeUsageRequestID <= 0 {
		errs = append(errs, fieldError("codeUsageRequestId", CodeRequired, "required"))
	}
	n.CodeType = "" // only EGS requests exist, so the code format is checked
	if errs = n.check("", errs); len(errs) > 0 {
		return errs
	}
	return put(ctx, c, requestsPath+"/"+strconv.FormatInt(codeUsageRequestID, 10), n.wire())
}

// CodeUpdate changes an approved code. Zero fields are not sent; at least one
// must be set.
type CodeUpdate struct {
	Description   string
	DescriptionAr string
	ActiveTo      time.Time
	LinkedCode    string
}

// Update changes an approved, published code.
func Update(ctx context.Context, c *eta.Client, t Type, itemCode string, u CodeUpdate) error {
	path, err := codePath(t, itemCode)
	if err != nil {
		return err
	}
	if u == (CodeUpdate{}) {
		return eta.FieldErrors{fieldError("update", CodeRequired, "nothing to change")}
	}
	return put(ctx, c, path, struct {
		Description   string `json:"codeDescriptionPrimaryLang,omitempty"`
		DescriptionAr string `json:"codeDescriptionSecondaryLang,omitempty"`
		ActiveTo      string `json:"activeTo,omitempty"`
		LinkedCode    string `json:"linkedCode,omitempty"`
	}{u.Description, u.DescriptionAr, formatTime(u.ActiveTo), u.LinkedCode})
}

func codesPath(t Type) (string, error) {
	if t != EGS && t != GS1 {
		return "", eta.FieldErrors{fieldError("codeType", CodeInvalid, "must be EGS or GS1")}
	}
	return basePath + "/" + string(t) + "/codes", nil
}

func codePath(t Type, itemCode string) (string, error) {
	p, err := codesPath(t)
	if err != nil {
		return "", err
	}
	switch itemCode {
	case "":
		return "", eta.FieldErrors{fieldError("itemCode", CodeRequired, "required")}
	case ".", "..": // would change the path
		return "", eta.FieldErrors{fieldError("itemCode", CodeInvalid, "not a code")}
	}
	return p + "/" + url.PathEscape(itemCode), nil
}

// Page is one page of a search. The SDK documents a bare array; an object with
// "result" and "metadata" is accepted too. TotalPages and TotalCount are 0
// when the answer does not give them.
type Page[T any] struct {
	Items      []T
	TotalPages int
	TotalCount int
}

// errNoList keeps an unexpected answer from reading as "nothing there".
var errNoList = errors.New("codes: the answer is neither a list nor has a result list")

// UnmarshalJSON reads either shape and rejects any other, so that an
// unexpected answer is not taken for "no results".
func (p *Page[T]) UnmarshalJSON(b []byte) error {
	*p = Page[T]{}
	if t := bytes.TrimSpace(b); len(t) > 0 && t[0] == '[' {
		return json.Unmarshal(t, &p.Items)
	}
	var w struct {
		Result   *[]T `json:"result"`
		Metadata struct {
			TotalPages int `json:"totalPages"`
			TotalCount int `json:"totalCount"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	if w.Result == nil {
		return errNoList
	}
	p.Items, p.TotalPages, p.TotalCount = *w.Result, w.Metadata.TotalPages, w.Metadata.TotalCount
	return nil
}

// Request statuses, request types and sort orders of SearchMyRequests.
const (
	StatusSubmitted = "Submitted"
	StatusApproved  = "Approved"
	StatusRejected  = "Rejected"

	RequestNew     = "New"
	RequestReusage = "Reusage"

	Ascending  = "Ascending" // by request creation time
	Descending = "Descending"
)

// RequestsQuery filters SearchMyRequests; zero fields are not sent.
type RequestsQuery struct {
	ItemCode        string
	CodeName        string
	CodeDescription string
	ParentLevelName string
	ParentItemCode  string
	ActiveFrom      time.Time
	ActiveTo        time.Time
	Active          *bool
	Status          string
	RequestType     string
	OrderDirection  string
	PageNo          int
	PageSize        int // ETA caps it at an unpublished maximum
}

// Taxpayer names a taxpayer in a request.
type Taxpayer struct {
	RIN    string `json:"rin"`
	Name   string `json:"name"`
	NameAr string `json:"nameAr"`
}

// Request is a code usage request of this taxpayer. Dates are kept as ETA
// wrote them.
type Request struct {
	CodeUsageRequestID int64    `json:"codeUsageRequestID"`
	CodeTypeName       string   `json:"codeTypeName"`
	CodeID             int64    `json:"codeID"`
	ItemCode           string   `json:"itemCode"`
	CodeName           string   `json:"codeName"`
	Description        string   `json:"description"`
	ParentCodeID       int64    `json:"parentCodeID"`
	ParentItemCode     string   `json:"parentItemCode"`
	ParentLevelName    string   `json:"parentLevelName"`
	LevelName          string   `json:"levelName"`
	RequestCreated     string   `json:"requestCreationDateTimeUtc"`
	CodeCreated        string   `json:"codeCreationDateTimeUtc"`
	ActiveFrom         string   `json:"activeFrom"`
	ActiveTo           string   `json:"activeTo"`
	Active             bool     `json:"active"`
	Status             string   `json:"status"`
	Owner              Taxpayer `json:"ownerTaxpayer"`
	Requester          Taxpayer `json:"requesterTaxpayer"`
	// Categorization is left raw: the SDK's description of it is ambiguous.
	Categorization json.RawMessage `json:"codeCategorization"`
}

// SearchMyRequests lists this taxpayer's code requests. Limit: one call every
// 5 seconds.
func SearchMyRequests(ctx context.Context, c *eta.Client, q RequestsQuery) (*Page[Request], error) {
	v := query{}
	v.str("ItemCode", q.ItemCode)
	v.str("CodeName", q.CodeName)
	v.str("CodeDescription", q.CodeDescription)
	v.str("ParentLevelName", q.ParentLevelName)
	v.str("ParentItemCode", q.ParentItemCode)
	v.str("ActiveFrom", formatTime(q.ActiveFrom))
	v.str("ActiveTo", formatTime(q.ActiveTo))
	v.flag("Active", q.Active)
	v.str("Status", q.Status)
	v.str("RequestType", q.RequestType)
	v.str("OrderDirections", q.OrderDirection)
	v.num("Pn", int64(q.PageNo))
	v.num("Ps", int64(q.PageSize))
	return search[Request](ctx, c, v.on(basePath+"/requests/my"))
}

// PublishedQuery filters SearchPublished; zero fields are not sent.
type PublishedQuery struct {
	CodeLookupValue       string
	ParentCodeLookupValue string
	CodeID                int64
	CodeName              string
	CodeDescription       string
	TaxpayerRIN           string
	ParentCodeID          int64
	ParentLevelName       string
	OnlyActive            *bool
	ActiveFrom            time.Time
	ActiveTo              time.Time
	CodeTypeLevelNumber   int
	PageNo                int
	PageSize              int
}

// PublishedCode is a row of SearchPublished.
type PublishedCode struct {
	CodeID                int64  `json:"codeID"`
	CodeLookupValue       string `json:"CodeLookupValue"`
	Name                  string `json:"codeNamePrimaryLang"`
	NameAr                string `json:"codeNameSecondaryLang"`
	Description           string `json:"codeDescriptionPrimaryLang"`
	DescriptionAr         string `json:"codeDescriptionSecondaryLang"`
	ActiveFrom            string `json:"activeFrom"`
	ActiveTo              string `json:"activeTo"`
	Active                bool   `json:"active"`
	ParentCodeID          int64  `json:"parentCodeID"`
	ParentCodeLookupValue string `json:"ParentCodeLookupValue"`
	ParentName            string `json:"parentCodeNamePrimaryLang"`
	ParentNameAr          string `json:"parentCodeNameSecondaryLang"`
	ParentLevelName       string `json:"parentLevelName"`
	CodeTypeID            int64  `json:"codeTypeID"`
	CodeTypeName          string `json:"codeTypeNamePrimaryLang"`
	LevelID               int64  `json:"CodeTypeLevelID"`
	LevelName             string `json:"codeTypeLevelNamePrimaryLang"`
	LevelNameAr           string `json:"codeTypeLevelNameSecondaryLang"`
	LinkedCode            string `json:"linkedCode"`
}

// SearchPublished searches the published codes of a catalog. Limit: one call
// every 10 seconds.
func SearchPublished(ctx context.Context, c *eta.Client, t Type, q PublishedQuery) (*Page[PublishedCode], error) {
	path, err := codesPath(t)
	if err != nil {
		return nil, err
	}
	v := query{}
	v.str("CodeLookupValue", q.CodeLookupValue)
	v.str("ParentCodeLookupValue", q.ParentCodeLookupValue)
	v.num("CodeID", q.CodeID)
	v.str("CodeName", q.CodeName)
	v.str("CodeDescription", q.CodeDescription)
	v.str("TaxpayerRIN", q.TaxpayerRIN)
	v.num("ParentCodeID", q.ParentCodeID)
	v.str("ParentLevelName", q.ParentLevelName)
	v.flag("OnlyActive", q.OnlyActive)
	v.str("ActiveFrom", formatTime(q.ActiveFrom))
	v.str("ActiveTo", formatTime(q.ActiveTo))
	v.num("CodeTypeLevelNumber", int64(q.CodeTypeLevelNumber))
	v.num("Pn", int64(q.PageNo))
	v.num("Ps", int64(q.PageSize))
	return search[PublishedCode](ctx, c, v.on(path))
}

// CodeDetails is the answer of Get. Its field names differ from those of
// PublishedCode, as they do in the SDK.
type CodeDetails struct {
	CodeID                int64  `json:"codeID"`
	Name                  string `json:"codeName"`
	NameAr                string `json:"codeNameAr"`
	Description           string `json:"description"`
	DescriptionAr         string `json:"descriptionAr"`
	ActiveFrom            string `json:"activeFrom"`
	ActiveTo              string `json:"activeTo"`
	Active                bool   `json:"active"`
	CodeTypeID            int64  `json:"codeTypeID"`
	LevelID               int64  `json:"CodeTypeLevelID"`
	LevelName             string `json:"codeTypeLevelNamePrimaryLang"`
	LevelNameAr           string `json:"codeTypeLevelNameSecondaryLang"`
	ParentCodeID          int64  `json:"ParentCodeID"`
	ParentItemCode        string `json:"parentItemCode"`
	ParentCodeLookupValue string `json:"ParentCodeLookupValue"`
	ParentName            string `json:"parentCodeName"`
	ParentNameAr          string `json:"parentCodeNameAr"`
	ParentDescription     string `json:"parentDescription"`
	ParentDescriptionAr   string `json:"parentDescriptionAr"`
	ParentLevelName       string `json:"parentLevelName"`
	ParentActiveFrom      string `json:"parentActiveFrom"`
	ParentActiveTo        string `json:"parentActiveTo"`
	ParentActive          bool   `json:"parentActive"`
}

// Get returns one published code. An unknown code is expected to be an
// *eta.APIError of kind eta.KindNotFound, which the SDK does not state.
func Get(ctx context.Context, c *eta.Client, t Type, itemCode string) (*CodeDetails, error) {
	path, err := codePath(t, itemCode)
	if err != nil {
		return nil, err
	}
	d, err := get[CodeDetails](ctx, c, path)
	if err == nil && *d == (CodeDetails{}) {
		return nil, errors.New("codes: the answer holds no code details")
	}
	return d, err
}

func get[T any](ctx context.Context, c *eta.Client, path string) (*T, error) {
	var out T
	if err := c.Do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// search is get for a page of results. An empty body decodes into nothing, so
// it is refused here rather than read as an empty page.
func search[T any](ctx context.Context, c *eta.Client, path string) (*Page[T], error) {
	var out *Page[T]
	if err := c.Do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errNoList
	}
	return out, nil
}

type query url.Values

func (q query) str(k, v string) {
	if v != "" {
		url.Values(q).Set(k, v)
	}
}

func (q query) num(k string, v int64) {
	if v > 0 {
		q.str(k, strconv.FormatInt(v, 10))
	}
}

func (q query) flag(k string, v *bool) {
	if v != nil {
		q.str(k, strconv.FormatBool(*v))
	}
}

func (q query) on(path string) string {
	if len(q) == 0 {
		return path
	}
	return path + "?" + url.Values(q).Encode()
}

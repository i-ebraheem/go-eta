package codes_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/codes"
)

func TestEGSCode(t *testing.T) {
	code, err := codes.NewEGSCode("674859545", "AB-12")
	if err != nil || code != "EG-674859545-AB-12" {
		t.Fatal(code, err)
	}
	rin, internal, err := codes.ParseEGSCode(code)
	if err != nil || rin != "674859545" || internal != "AB-12" {
		t.Fatal(rin, internal, err)
	}
	for _, bad := range []string{"", "EG-674859545", "EG-674859545-", "EG-67485954-1", "EG-67485954X-1",
		"eg-674859545-1", "EG-674859545- 1", "EG-674859545-1\n"} {
		var fe eta.FieldErrors
		if _, _, err := codes.ParseEGSCode(bad); !errors.As(err, &fe) {
			t.Errorf("%q accepted: %v", bad, err)
		}
	}
}

func TestValidateGTIN(t *testing.T) {
	for _, good := range []string{"96385074", "036000291452", "4006381333931", "10614141000415"} {
		if err := codes.ValidateGTIN(good); err != nil {
			t.Errorf("%s: %v", good, err)
		}
	}
	for bad, code := range map[string]string{"4006381333932": codes.CodeCheckDigit, "96385075": codes.CodeCheckDigit,
		"123": codes.CodeInvalid, "400638133393A": codes.CodeInvalid, "": codes.CodeInvalid, "123456789": codes.CodeInvalid} {
		var fe eta.FieldErrors
		if err := codes.ValidateGTIN(bad); !errors.As(err, &fe) || fe[0].Code != code {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

type call struct {
	method, path, query, body string
}

// server answers every API call with status and answer, recording the last.
func server(t *testing.T, status int, answer string) (*eta.Client, *call) {
	t.Helper()
	got := &call{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect/token" {
			io.WriteString(w, `{"access_token":"tok","expires_in":3600}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		*got = call{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, string(b)}
		w.WriteHeader(status)
		io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	c, err := eta.New(eta.Options{Endpoints: eta.Endpoints{Identity: srv.URL, API: srv.URL},
		ClientID: "cid", ClientSecret: "secret", MinInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	return c, got
}

var ctx = context.Background()

func item(internal string) codes.NewCode {
	cairo := time.FixedZone("Cairo", 2*3600)
	return codes.NewCode{ParentCode: "10000051", ItemCode: "EG-674859545-" + internal,
		CodeName: "bottle of water", CodeNameAr: "قارورة ماء",
		ActiveFrom: time.Date(2027, 1, 1, 2, 0, 0, 0, cairo)}
}

func TestCreate(t *testing.T) {
	c, got := server(t, 200, `{"passedItemsCount":1,"failedItems":[]}`)
	res, err := codes.Create(ctx, c, []codes.NewCode{item("1")})
	if err != nil || res.PassedCount != 1 || len(res.Failed) != 0 {
		t.Fatal(res, err)
	}
	want := `{"items":[{"codeType":"EGS","parentCode":"10000051","itemCode":"EG-674859545-1",` +
		`"codeName":"bottle of water","codeNameAr":"قارورة ماء","activeFrom":"2027-01-01T00:00:00Z"}]}`
	if got.method != "POST" || got.path != "/api/v1.0/codetypes/requests/codes" || got.body != want {
		t.Errorf("sent %+v", got)
	}
}

func TestCreateEmptyAnswer(t *testing.T) {
	c, _ := server(t, 200, "")
	res, err := codes.Create(ctx, c, []codes.NewCode{item("1")})
	if err != nil || res.PassedCount != -1 {
		t.Fatal(res, err)
	}
}

func TestCreateFailuresInside200(t *testing.T) {
	two := []codes.NewCode{item("1"), item("2")}
	for name, tc := range map[string]struct {
		answer string
		index  int
		code   string
	}{
		"failedItems by code":  {`{"passedItemsCount":1,"failedItems":[{"itemCode":"EG-674859545-2","errors":["already registered"]}]}`, 1, "EG-674859545-2"},
		"failedItems by index": {`{"failedItems":[{"index":1,"error":{"code":"Not Found","message":"parent"}}]}`, 1, "EG-674859545-2"},
		"list":                 {`[{},{"error":{"code":"Bad request","message":"exists"}}]`, 1, "EG-674859545-2"},
		"wrapped error":        {`{"error":{"code":"Bad request","message":"exists"}}`, -1, ""},
		"flat error":           {`{"code":"Not Found","message":"parent code"}`, -1, ""},
		"string error":         {`{"error":"exists"}`, -1, ""},
		"short count":          {`{"passedItemsCount":1}`, -1, ""},
	} {
		c, _ := server(t, 200, tc.answer)
		res, err := codes.Create(ctx, c, two)
		var ie *codes.ItemsError
		if !errors.As(err, &ie) || res == nil || len(ie.Failed) != 1 {
			t.Errorf("%s: %+v %v", name, res, err)
			continue
		}
		f := ie.Failed[0]
		if f.Index != tc.index || f.ItemCode != tc.code || (f.Error.Message == "" && len(f.Error.Details) == 0) {
			t.Errorf("%s: %+v", name, f)
		}
		if string(res.Raw) != tc.answer || err.Error() == "" {
			t.Errorf("%s: raw %s", name, res.Raw)
		}
	}
}

func TestCreateValidation(t *testing.T) {
	c, got := server(t, 200, "")
	bad := item("1")
	bad.ItemCode, bad.CodeNameAr, bad.ActiveTo = "X1", "", bad.ActiveFrom
	_, err := codes.Create(ctx, c, []codes.NewCode{item("1"), bad})
	var fe eta.FieldErrors
	if !errors.As(err, &fe) || len(fe) != 3 || fe[0].Field != "items[1].codeNameAr" {
		t.Fatal(err)
	}
	if _, err := codes.Create(ctx, c, nil); !errors.As(err, &fe) {
		t.Fatal(err)
	}
	if got.method != "" {
		t.Error("invalid input was sent")
	}
}

func TestSearchMyRequests(t *testing.T) {
	yes := true
	for name, answer := range map[string]string{
		"array":   `[{"codeUsageRequestID":58985,"itemCode":"EG-1","status":"Approved","ownerTaxpayer":{"rin":"113317713"}}]`,
		"wrapped": `{"result":[{"codeUsageRequestID":58985,"itemCode":"EG-1","status":"Approved","ownerTaxpayer":{"rin":"113317713"}}],"metadata":{"totalPages":2,"totalCount":11}}`,
	} {
		c, got := server(t, 200, answer)
		p, err := codes.SearchMyRequests(ctx, c, codes.RequestsQuery{ItemCode: "EG-1", Active: &yes,
			Status: codes.StatusApproved, OrderDirection: codes.Descending, PageNo: 2, PageSize: 10})
		if err != nil || len(p.Items) != 1 || p.Items[0].CodeUsageRequestID != 58985 || p.Items[0].Owner.RIN != "113317713" {
			t.Fatal(name, p, err)
		}
		if name == "wrapped" && (p.TotalPages != 2 || p.TotalCount != 11) {
			t.Error(p)
		}
		if got.path != "/api/v1.0/codetypes/requests/my" ||
			got.query != "Active=true&ItemCode=EG-1&OrderDirections=Descending&Pn=2&Ps=10&Status=Approved" {
			t.Errorf("sent %+v", got)
		}
	}
	for _, answer := range []string{`{"message":"x"}`, `null`} {
		c, _ := server(t, 200, answer)
		if _, err := codes.SearchMyRequests(ctx, c, codes.RequestsQuery{}); err == nil {
			t.Errorf("%s taken for an empty result", answer)
		}
	}
}

func TestSearchPublished(t *testing.T) {
	c, got := server(t, 200, `[{"codeID":1,"CodeLookupValue":"4006381333931","codeNamePrimaryLang":"Water","active":true}]`)
	no := false
	p, err := codes.SearchPublished(ctx, c, codes.GS1, codes.PublishedQuery{CodeName: "a b", OnlyActive: &no,
		ActiveFrom: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil || p.Items[0].CodeLookupValue != "4006381333931" || p.Items[0].Name != "Water" || !p.Items[0].Active {
		t.Fatal(p, err)
	}
	if got.path != "/api/v1.0/codetypes/GS1/codes" || got.query != "ActiveFrom=2027-01-01T00%3A00%3A00Z&CodeName=a+b&OnlyActive=false" {
		t.Errorf("sent %+v", got)
	}
	if _, err := codes.SearchPublished(ctx, c, "x/y", codes.PublishedQuery{}); err == nil {
		t.Error("unknown code type accepted")
	}
}

func TestGet(t *testing.T) {
	c, got := server(t, 200, `{"codeID":942982,"codeName":"Water","ParentCodeID":5942,"CodeTypeLevelID":8,"parentActive":true}`)
	d, err := codes.Get(ctx, c, codes.EGS, "EG-113317713-a/b?c")
	if err != nil || d.CodeID != 942982 || d.ParentCodeID != 5942 || d.LevelID != 8 || !d.ParentActive {
		t.Fatal(d, err)
	}
	if got.method != "GET" || got.path != "/api/v1.0/codetypes/EGS/codes/EG-113317713-a%2Fb%3Fc" || got.query != "" {
		t.Errorf("sent %+v", got)
	}
	for _, bad := range []string{"", ".", ".."} {
		if _, err := codes.Get(ctx, c, codes.EGS, bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	c, _ = server(t, 404, `{"error":{"code":"NotFound","message":"no"}}`)
	var ae *eta.APIError
	if _, err := codes.Get(ctx, c, codes.EGS, "x"); !errors.As(err, &ae) || ae.Kind() != eta.KindNotFound {
		t.Error(err)
	}
}

func TestUpdates(t *testing.T) {
	c, got := server(t, 200, "")
	if err := codes.UpdateRequest(ctx, c, 55869, item("1")); err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(got.body), &body); err != nil {
		t.Fatal(err)
	}
	if got.method != "PUT" || got.path != "/api/v1.0/codetypes/requests/codes/55869" || body["codeType"] != nil || body["parentCode"] != "10000051" {
		t.Errorf("sent %+v", got)
	}
	if err := codes.Update(ctx, c, codes.EGS, "EG-113317713-1234", codes.CodeUpdate{Description: "d", DescriptionAr: "و",
		ActiveTo: time.Date(2027, 5, 21, 23, 59, 0, 0, time.UTC), LinkedCode: "EG-674859545-9875"}); err != nil {
		t.Fatal(err)
	}
	want := `{"codeDescriptionPrimaryLang":"d","codeDescriptionSecondaryLang":"و","activeTo":"2027-05-21T23:59:00Z","linkedCode":"EG-674859545-9875"}`
	if got.method != "PUT" || got.path != "/api/v1.0/codetypes/EGS/codes/EG-113317713-1234" || got.body != want {
		t.Errorf("sent %+v", got)
	}
	if err := codes.Update(ctx, c, codes.EGS, "x", codes.CodeUpdate{}); err == nil {
		t.Error("empty update accepted")
	}
	if err := codes.UpdateRequest(ctx, c, 0, codes.NewCode{}); err == nil {
		t.Error("empty request accepted")
	}

	c, _ = server(t, 200, `{"error":{"code":"Bad request","message":"no such registration"}}`)
	var ae *eta.APIError
	if err := codes.UpdateRequest(ctx, c, 1, item("1")); !errors.As(err, &ae) || ae.Code != "Bad request" {
		t.Error(err)
	}
	c, _ = server(t, 400, `{"error":{"code":"Bad request","message":"no"}}`)
	if err := codes.Update(ctx, c, codes.EGS, "x", codes.CodeUpdate{Description: "d"}); !errors.As(err, &ae) || ae.Status != 400 {
		t.Error(err)
	}
}

func TestCreateUnknownCodeType(t *testing.T) {
	c, got := server(t, 200, "")
	it := item("1")
	it.CodeType = "EG5"
	_, err := codes.Create(ctx, c, []codes.NewCode{it})
	var fe eta.FieldErrors
	if !errors.As(err, &fe) || fe[0].Field != "items[0].codeType" || got.method != "" {
		t.Errorf("%v, sent %q", err, got.body)
	}
}

// An answer with no body is not a list of nothing.
func TestSearchEmptyAnswer(t *testing.T) {
	searches := map[string]func(*eta.Client) (int, error){
		"my requests": func(c *eta.Client) (int, error) {
			p, err := codes.SearchMyRequests(ctx, c, codes.RequestsQuery{})
			if p == nil {
				return 0, err
			}
			return len(p.Items), err
		},
		"published": func(c *eta.Client) (int, error) {
			p, err := codes.SearchPublished(ctx, c, codes.EGS, codes.PublishedQuery{})
			if p == nil {
				return 0, err
			}
			return len(p.Items), err
		},
	}
	for name, search := range searches {
		for _, tc := range []struct {
			status int
			answer string
		}{{200, ""}, {200, " \r\n"}, {204, ""}} {
			c, _ := server(t, tc.status, tc.answer)
			if _, err := search(c); err == nil {
				t.Errorf("%s: %d %q taken for an empty result", name, tc.status, tc.answer)
			}
		}
		for _, answer := range []string{`[]`, `{"result":[],"metadata":{"totalPages":0,"totalCount":0}}`} {
			c, _ := server(t, 200, answer)
			if n, err := search(c); err != nil || n != 0 {
				t.Errorf("%s: %s: %d %v", name, answer, n, err)
			}
		}
	}
}

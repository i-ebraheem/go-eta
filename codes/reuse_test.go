package codes_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/codes"
)

func TestRequestReuse(t *testing.T) {
	var method, path, sent, answer string
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect/token" {
			io.WriteString(w, `{"access_token":"tok","expires_in":3600}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		method, path, sent = r.Method, r.URL.Path, string(b)
		calls++
		io.WriteString(w, answer)
	}))
	defer srv.Close()
	c, err := eta.New(eta.Options{Endpoints: eta.Endpoints{Identity: srv.URL, API: srv.URL},
		ClientID: "cid", ClientSecret: "secret", MinInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	items := []codes.Reuse{{ItemCode: "EG-100000053-10011", Comment: "used in my factory"},
		{CodeType: codes.GS1, ItemCode: "6224000000000"}}

	res, err := codes.RequestReuse(ctx, c, items)
	if err != nil || len(res.Failed) != 0 {
		t.Fatal(err)
	}
	want := `{"items":[{"codetype":"EGS","itemCode":"EG-100000053-10011","comment":"used in my factory"},{"codetype":"GS1","itemCode":"6224000000000","comment":""}]}`
	if method != "PUT" || path != "/api/v1.0/codetypes/requests/codeusages" || sent != want {
		t.Errorf("%s %s %s", method, path, sent)
	}
	for _, answer = range []string{
		`{"error":{"code":"ValidationError","message":"already used"}}`,
		`{"code":"ValidationError","message":"already used"}`,
		`{"passedItemsCount":1,"failedItems":[{"index":1,"error":{"code":"ValidationError","message":"already used"}}]}`,
	} {
		res, err = codes.RequestReuse(ctx, c, items)
		var ie *codes.ItemsError
		if !errors.As(err, &ie) || res == nil || ie.Failed[0].Error.Code != "ValidationError" {
			t.Errorf("%s: %v", answer, err)
		}
	}
	if ie := res.Failed[0]; ie.Index != 1 || ie.ItemCode != "6224000000000" {
		t.Errorf("%+v", ie)
	}
	calls = 0
	for _, bad := range [][]codes.Reuse{nil, {{}}, {{CodeType: "X", ItemCode: "a"}}} {
		var fe eta.FieldErrors
		if _, err := codes.RequestReuse(ctx, c, bad); !errors.As(err, &fe) {
			t.Errorf("%v: %v", bad, err)
		}
	}
	if calls != 0 {
		t.Error("invalid input was sent")
	}
}

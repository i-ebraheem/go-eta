package doctypes_test

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/doctypes"
)

func client(t *testing.T, answers map[string]string) *eta.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect/token" {
			io.WriteString(w, `{"access_token":"tok","expires_in":3600}`)
			return
		}
		body, ok := answers[r.Method+" "+r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	c, err := eta.New(eta.Options{Endpoints: eta.Endpoints{Identity: srv.URL, API: srv.URL},
		ClientID: "cid", ClientSecret: "secret", MinInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const summary = `{"id":45,"name":"i","description":"Invoice","activeFrom":"2015-02-13T13:15Z","activeTo":null,
	"documentTypeVersions":[{"id":454,"name":"1.0","description":"v","versionNumber":1.0,"status":"published",
	"activeFrom":"2015-02-13T13:15Z","activeTo":"2027-03-01T00:00:00Z"}]`

func TestListGetVersion(t *testing.T) {
	schema := `{"type":"object"}`
	c := client(t, map[string]string{
		"GET /api/v1.0/documenttypes": `{"result":[` + summary + `}]}`,
		"GET /api/v1.0/documenttypes/45": summary + `,"workflowParameters":[
			{"id":1,"parameter":"Rejection time limit in hours","value":168,"activeFrom":"2020-01-01T00:00Z","activeTo":"2023-01-01T00:00Z"},
			{"id":2,"parameter":"Rejection time limit in hours","value":72,"activeFrom":"2023-01-01T00:00Z"},
			{"id":3,"parameter":"Other","value":"5","activeFrom":"2030-01-01T00:00Z"}]}`,
		"GET /api/v1.0/documenttypes/45/versions/454": `{"typeName":"i","name":"1.0","versionNumber":"1.0","status":"published",
			"jsonSchema":"` + base64.StdEncoding.EncodeToString([]byte(schema)) + `"}`,
	})
	ctx := context.Background()
	types, err := doctypes.List(ctx, c)
	if err != nil || len(types) != 1 || types[0].Versions[0].ID != 454 || !types[0].ActiveTo.IsZero() {
		t.Fatalf("%+v %v", types, err)
	}
	d, err := doctypes.Get(ctx, c, types[0].ID)
	if err != nil || len(d.WorkflowParameters) != 3 {
		t.Fatalf("%+v %v", d, err)
	}
	change := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)
	for at, want := range map[time.Time]string{change.Add(-time.Second): "168", change: "72", change.AddDate(5, 0, 0): "72"} {
		p, ok := d.ParameterAt(doctypes.RejectionTimeLimitHours, at)
		if !ok || p.Value.String() != want {
			t.Errorf("%s: %s %v", at, p.Value, ok)
		}
	}
	if _, ok := d.ParameterAt(doctypes.RejectionTimeLimitHours, time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)); ok {
		t.Error("a parameter before the first")
	}
	if got := d.ParametersAt(change); len(got) != 1 || got[0].ID != 2 {
		t.Errorf("%+v", got)
	}
	v, err := doctypes.GetVersion(ctx, c, 45, 454)
	if err != nil || string(v.JSONSchema) != schema || v.TypeName != "i" || v.VersionNumber != eta.MustAmount("1") {
		t.Fatalf("%+v %v", v, err)
	}
}

func TestUnexpectedAnswers(t *testing.T) {
	ctx := context.Background()
	for _, body := range []string{`{}`, `{"items":[]}`, ``, `null`} {
		c := client(t, map[string]string{"GET /api/v1.0/documenttypes": body, "GET /api/v1.0/documenttypes/1": body,
			"GET /api/v1.0/documenttypes/1/versions/2": body})
		if _, err := doctypes.List(ctx, c); err == nil {
			t.Errorf("List accepts %q", body)
		}
		if _, err := doctypes.Get(ctx, c, 1); err == nil {
			t.Errorf("Get accepts %q", body)
		}
		if _, err := doctypes.GetVersion(ctx, c, 1, 2); err == nil {
			t.Errorf("GetVersion accepts %q", body)
		}
	}
	c := client(t, map[string]string{"GET /api/v1.0/documenttypes": `[]`})
	if got, err := doctypes.List(ctx, c); err != nil || len(got) != 0 {
		t.Errorf("%v %v", got, err)
	}
}

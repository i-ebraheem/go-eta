package eta_test

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta"
)

const (
	optSecret = "client-secret-value"
	optToken  = "access-token-value"
	optKey    = "preshared-key-value"
)

func optionsFake(api http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect/token" {
			w.Header().Set("correlationId", "token-call")
			io.WriteString(w, `{"access_token":"`+optToken+`","expires_in":3600}`)
			return
		}
		api(w, r)
	}
}

func optionsFor(url string) eta.Options {
	return eta.Options{Endpoints: eta.Endpoints{Identity: url, API: url}, ClientID: "client-id", ClientSecret: optSecret,
		POS: &eta.POSCredentials{Serial: "POS1", PreSharedKey: optKey}, MinInterval: -1}
}

func TestLanguageObserveAndCorrelationID(t *testing.T) {
	var language []string
	srv := httptest.NewServer(optionsFake(func(w http.ResponseWriter, r *http.Request) {
		language = append(language, r.Header.Get("Accept-Language"))
		w.Header().Set("correlationId", "corr-"+r.URL.Query().Get("n"))
		if r.URL.Path == "/bad" {
			// An answer that echoes everything it was given.
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"code":"x","message":"`+r.Header.Get("Authorization")+" "+optSecret+" "+optKey+`"}`)
			return
		}
		io.WriteString(w, `{"name":"a person"}`)
	}))
	defer srv.Close()
	var mu sync.Mutex
	var seen []eta.Exchange
	o := optionsFor(srv.URL)
	o.Language = "ar"
	o.Observe = func(x eta.Exchange) {
		mu.Lock()
		seen = append(seen, x)
		mu.Unlock()
	}
	c, err := eta.New(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := c.Do(ctx, http.MethodGet, "/ok?n=1", nil, nil); err != nil {
		t.Fatal(err)
	}
	err = c.Do(ctx, http.MethodPost, "/bad?n=2&leak="+optToken, []byte(`{}`), nil)
	var ae *eta.APIError
	if !errors.As(err, &ae) || ae.CorrelationID != "corr-2" {
		t.Fatalf("%v", err)
	}
	if strings.Join(language, ",") != "ar,ar" {
		t.Errorf("Accept-Language %v", language)
	}
	if len(seen) != 2 {
		t.Fatalf("%d exchanges: the token call must not be one", len(seen))
	}
	first, second := seen[0], seen[1]
	if first.Method != "GET" || first.Path != "/ok?n=1" || first.Status != 200 || first.CorrelationID != "corr-1" ||
		first.Duration <= 0 || string(first.Body) != `{"name":"a person"}` {
		t.Errorf("%+v", first)
	}
	if second.Status != 400 || second.Method != "POST" {
		t.Errorf("%+v", second)
	}
	for _, x := range seen {
		all := x.Path + x.CorrelationID + string(x.Body)
		for _, secret := range []string{optSecret, optToken, optKey, "connect/token", "token-call"} {
			if strings.Contains(all, secret) {
				t.Errorf("Observe saw %q in %s", secret, all)
			}
		}
	}

	// A request without an answer is reported with status 0.
	srv.Close()
	seen = nil
	if err := c.Do(ctx, http.MethodGet, "/ok", nil, nil); err == nil {
		t.Fatal("no error")
	}
	if len(seen) != 1 || seen[0].Status != 0 || seen[0].Body != nil {
		t.Errorf("%+v", seen)
	}

	o.Language = "fr"
	if _, err := eta.New(o); err == nil {
		t.Error("an unknown language was accepted")
	}
}

func TestDefaultLanguage(t *testing.T) {
	got := ""
	srv := httptest.NewServer(optionsFake(func(w http.ResponseWriter, r *http.Request) { got = r.Header.Get("Accept-Language") }))
	defer srv.Close()
	c, err := eta.New(optionsFor(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil); err != nil || got != "en" {
		t.Errorf("%q %v", got, err)
	}
}

func TestRootCAs(t *testing.T) {
	srv := httptest.NewTLSServer(optionsFake(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	ctx := context.Background()

	plain, err := eta.New(optionsFor(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	if err := plain.Do(ctx, http.MethodGet, "/x", nil, nil); err == nil {
		t.Fatal("the test certificate is trusted without RootCAs")
	}
	o := optionsFor(srv.URL)
	o.RootCAs, o.HTTP = pool, &http.Client{Timeout: time.Minute}
	c, err := eta.New(o)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatal(err)
	}
	if o.HTTP.Transport != nil {
		t.Error("the caller's client was changed")
	}

	o.HTTP = &http.Client{Transport: http.DefaultTransport}
	if _, err := eta.New(o); err == nil {
		t.Error("accepted with a custom transport")
	}
	production, _ := eta.EnvProduction.Endpoints()
	for name, o := range map[string]eta.Options{
		"environment":             {Environment: eta.EnvProduction},
		"production and override": {Environment: eta.EnvProduction, Endpoints: eta.Endpoints{Identity: srv.URL, API: srv.URL}},
		"production addresses":    {Endpoints: production},
		"one production address":  {Environment: eta.EnvPreprod, Endpoints: eta.Endpoints{Identity: srv.URL, API: "https://API.invoicing.eta.gov.eg.:443"}},
	} {
		o.RootCAs = pool
		if _, err := eta.New(o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := eta.New(eta.Options{Environment: eta.EnvPreprod, RootCAs: pool}); err != nil {
		t.Error(err)
	}
}

func TestClockSkew(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 400, time.UTC)
	date := ""
	srv := httptest.NewServer(optionsFake(func(w http.ResponseWriter, r *http.Request) {
		if date == "" {
			w.Header()["Date"] = nil // send none
		} else {
			w.Header().Set("Date", date)
		}
	}))
	defer srv.Close()
	o := optionsFor(srv.URL)
	o.Now = func() time.Time { return now }
	c, err := eta.New(o)
	if err != nil {
		t.Fatal(err)
	}
	if skew, ok := c.ClockSkew(); ok || skew != 0 {
		t.Fatal(skew, ok)
	}
	// The token answer carries the real date; later answers replace it.
	for _, want := range []time.Duration{90 * time.Second, -time.Hour, 0} {
		date = now.Add(want).Format(http.TimeFormat)
		if err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil); err != nil {
			t.Fatal(err)
		}
		if skew, ok := c.ClockSkew(); !ok || skew != want {
			t.Errorf("%s %v, want %s", skew, ok, want)
		}
	}
	// An answer without a date keeps what is known.
	date = ""
	if err := c.Do(context.Background(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.ClockSkew(); !ok {
		t.Error("forgotten")
	}
}

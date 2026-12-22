package eta_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/etatest"
)

func newClient(t *testing.T, o eta.Options) *eta.Client {
	t.Helper()
	if o.ClientID == "" {
		o.ClientID, o.ClientSecret = "cid", "s3cr3t-value"
	}
	if o.MinInterval == 0 {
		o.MinInterval = -1
	}
	c, err := eta.New(o)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// serve starts a server and a client pointing at it.
func serve(t *testing.T, o eta.Options, h http.HandlerFunc) *eta.Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	o.Endpoints = eta.Endpoints{Identity: srv.URL, API: srv.URL}
	return newClient(t, o)
}

func tokenAnswer(w http.ResponseWriter, token string, ttl int) {
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": token, "expires_in": ttl})
}

func TestNewOptions(t *testing.T) {
	c := newClient(t, eta.Options{Environment: eta.EnvPreprod})
	if c.Endpoints().API != "https://api.preprod.invoicing.eta.gov.eg" {
		t.Errorf("%+v", c.Endpoints())
	}
	for name, o := range map[string]eta.Options{
		"no environment":  {},
		"unknown":         {Environment: "prod"},
		"half override":   {Environment: eta.EnvProduction, Endpoints: eta.Endpoints{API: "http://x"}},
		"credentials":     {Endpoints: eta.Endpoints{API: "http://u:p@x", Identity: "http://x"}},
		"not an http url": {Endpoints: eta.Endpoints{API: "x", Identity: "x"}},
	} {
		if _, err := eta.New(o); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestAuthAgainstFake(t *testing.T) {
	pos := &eta.POSCredentials{Serial: "S1", OSVersion: "os", ModelFramework: "1", PreSharedKey: "psk-value"}
	for name, p := range map[string]*eta.POSCredentials{"taxpayer": nil, "pos": pos} {
		t.Run(name, func(t *testing.T) {
			srv, ep := etatest.New(etatest.Options{TB: t, ClientID: "cid", ClientSecret: "s3cr3t-value", POS: p})
			ctx := context.Background()
			c := newClient(t, eta.Options{Endpoints: ep, POS: p})
			for range 2 {
				if _, err := c.Token(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if srv.TokenCalls != 1 {
				t.Errorf("token calls = %d", srv.TokenCalls)
			}
			bad := newClient(t, eta.Options{Endpoints: ep, POS: p, ClientID: "cid", ClientSecret: "wrong"})
			_, err := bad.Token(ctx)
			var ae *eta.APIError
			if !errors.As(err, &ae) || ae.Code != "invalid_client" || ae.Kind() != eta.KindAuth || !ae.Token {
				t.Fatalf("bad credentials: %v", err)
			}
		})
	}
}

func TestRetryOn401DropsTheUsedToken(t *testing.T) {
	srv, ep := etatest.New(etatest.Options{TB: t, ClientID: "cid", ClientSecret: "s3cr3t-value"})
	c := newClient(t, eta.Options{Endpoints: ep})
	ctx := context.Background()
	if _, err := c.Token(ctx); err != nil {
		t.Fatal(err)
	}
	srv.RevokeTokens()
	if err := c.Do(ctx, "GET", "/api/v1.0/documents/x/details", nil, nil); err != nil {
		t.Fatal(err)
	}
	if srv.TokenCalls != 2 {
		t.Errorf("token calls = %d, want 2", srv.TokenCalls)
	}

	// A second 401 is returned, not retried for ever.
	var calls atomic.Int32
	c = serve(t, eta.Options{}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect/token" {
			tokenAnswer(w, "t", 3600)
			return
		}
		calls.Add(1)
		w.WriteHeader(401)
	})
	var ae *eta.APIError
	if err := c.Do(ctx, "GET", "/a", nil, nil); !errors.As(err, &ae) || ae.Kind() != eta.KindAuth || calls.Load() != 2 {
		t.Errorf("%v after %d calls", err, calls.Load())
	}
}

// A request refused with an older token must not throw away a newer one.
func TestStale401KeepsNewerToken(t *testing.T) {
	var issued atomic.Int32
	release := make(chan struct{})
	arrived := make(chan struct{})
	c := serve(t, eta.Options{}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect/token" {
			tokenAnswer(w, "t"+string(rune('0'+issued.Add(1))), 3600)
			return
		}
		old := r.Header.Get("Authorization") == "Bearer t1"
		if old && r.URL.Path == "/slow" {
			close(arrived)
			<-release
		}
		if old {
			w.WriteHeader(401)
		}
	})
	ctx := context.Background()
	done := make(chan error)
	go func() { done <- c.Do(ctx, "GET", "/slow", nil, nil) }()
	<-arrived
	if err := c.Do(ctx, "GET", "/fast", nil, nil); err != nil { // replaces t1 with t2
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if issued.Load() != 2 {
		t.Errorf("tokens issued = %d, want 2", issued.Load())
	}
}

func TestConcurrentTokenFetch(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	c := serve(t, eta.Options{}, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		<-release
		tokenAnswer(w, "t", 3600)
	})
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if tok, err := c.Token(context.Background()); err != nil || tok != "t" {
				t.Error(tok, err)
			}
		}()
	}
	// A waiter gives up with its own context while the request is stuck.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	time.Sleep(10 * time.Millisecond)
	if _, err := c.Token(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiter: %v", err)
	}
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Errorf("token calls = %d", calls.Load())
	}
}

// When the caller making the shared request gives up, a waiter takes over.
func TestAbandonedTokenFetch(t *testing.T) {
	var calls atomic.Int32
	first := make(chan struct{})
	c := serve(t, eta.Options{}, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) == 1 {
			close(first)
			<-r.Context().Done()
			return
		}
		tokenAnswer(w, "t", 3600)
	})
	ctx, cancel := context.WithCancel(context.Background())
	leader := make(chan error)
	go func() { _, err := c.Token(ctx); leader <- err }()
	<-first
	waiter := make(chan error)
	go func() { _, err := c.Token(context.Background()); waiter <- err }()
	time.Sleep(10 * time.Millisecond)
	cancel()
	if err := <-leader; !errors.Is(err, context.Canceled) {
		t.Errorf("leader: %v", err)
	}
	if err := <-waiter; err != nil {
		t.Errorf("waiter: %v", err)
	}
}

func TestTokenEarlyRefresh(t *testing.T) {
	for _, tc := range []struct {
		ttl          int
		cached, gone time.Duration
	}{
		{3600, 54 * time.Minute, 55 * time.Minute},
		{60, 29 * time.Second, 30 * time.Second}, // short-lived tokens still cache
	} {
		var calls atomic.Int32
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		start := now
		c := serve(t, eta.Options{Now: func() time.Time { return now }}, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			tokenAnswer(w, "t", tc.ttl)
		})
		for _, step := range []struct {
			at   time.Duration
			want int32
		}{{0, 1}, {tc.cached, 1}, {tc.gone, 2}} {
			now = start.Add(step.at)
			if _, err := c.Token(context.Background()); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != step.want {
				t.Errorf("ttl %d at %v: %d calls, want %d", tc.ttl, step.at, calls.Load(), step.want)
			}
		}
	}
}

func TestThrottleHonoursContext(t *testing.T) {
	var calls atomic.Int32
	c := serve(t, eta.Options{MinInterval: time.Hour}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect/token" {
			tokenAnswer(w, "t", 3600)
			return
		}
		calls.Add(1)
	})
	if err := c.Do(context.Background(), "GET", "/a", nil, nil); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		began := time.Now()
		err := c.Do(ctx, "GET", "/a", nil, nil)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(began) > 5*time.Second {
			t.Fatalf("%v after %v", err, time.Since(began))
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Do(ctx, "GET", "/a", nil, nil); !errors.Is(err, context.Canceled) || calls.Load() != 1 {
		t.Errorf("%v, %d calls", err, calls.Load())
	}
}

func TestErrorKindsAndRetryAfter(t *testing.T) {
	now := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	var status int
	var header, body string
	c := serve(t, eta.Options{Now: func() time.Time { return now }}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect/token" {
			tokenAnswer(w, "t", 3600)
			return
		}
		if header != "" {
			w.Header().Set("Retry-After", header)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})
	for _, tc := range []struct {
		status       int
		header, body string
		kind         eta.ErrorKind
		after        time.Duration
		temporary    bool
	}{
		{429, "7", "", eta.KindRateLimited, 7 * time.Second, true},
		{503, now.Add(90 * time.Second).Format(http.TimeFormat), "", eta.KindRateLimited, 90 * time.Second, true},
		{429, now.Add(-time.Minute).Format(http.TimeFormat), "", eta.KindRateLimited, 0, true},
		{429, "-5", "", eta.KindRateLimited, 0, true},
		{429, "99999999999999", "", eta.KindRateLimited, 7 * 24 * time.Hour, true},
		{422, "", "", eta.KindDuplicate, 0, true},
		{400, "", `{"error":{"code":"DuplicateSubmission"}}`, eta.KindDuplicate, 0, true},
		{400, "", `{"code":"MaximumSizeExceeded"}`, eta.KindTooLarge, 0, false},
		{400, "", `{"error":{"code":"BadStructure"}}`, eta.KindBadRequest, 0, false},
		{413, "", "", eta.KindTooLarge, 0, false},
		{401, "", "", eta.KindAuth, 0, false},
		{403, "", "", eta.KindAuth, 0, false},
		{404, "", "", eta.KindNotFound, 0, false},
		{500, "", "", eta.KindServer, 0, true},
		{408, "", "", eta.KindServer, 0, true},
		{409, "", "", eta.KindOther, 0, false},
		{302, "", "", eta.KindOther, 0, false},
	} {
		status, header, body = tc.status, tc.header, tc.body
		err := c.Do(context.Background(), "GET", "/a", nil, nil)
		var ae *eta.APIError
		if !errors.As(err, &ae) || ae.Kind() != tc.kind || ae.RetryAfter != tc.after || ae.Temporary() != tc.temporary {
			t.Errorf("%d %q: %v kind=%s after=%v", tc.status, tc.header, err, ae.Kind(), ae.RetryAfter)
		}
	}
}

func TestSecretsNeverInErrors(t *testing.T) {
	basic := base64.StdEncoding.EncodeToString([]byte("cid:s3cr3t-value"))
	echo := "s3cr3t-value " + basic + " psk-value access-token-value"
	var tokenStatus = 200
	c := serve(t, eta.Options{POS: &eta.POSCredentials{PreSharedKey: "psk-value"}}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect/token" && tokenStatus == 200 {
			tokenAnswer(w, "access-token-value", 3600)
			return
		}
		w.WriteHeader(400)
		_ = json.NewEncoder(w).Encode(map[string]any{"error_description": echo, "error": echo})
		_ = json.NewEncoder(w).Encode(map[string]any{"message": echo})
	})
	check := func(err error) {
		t.Helper()
		var ae *eta.APIError
		if !errors.As(err, &ae) {
			t.Fatal(err)
		}
		all, _ := json.Marshal(ae)
		for _, secret := range []string{"s3cr3t-value", basic, "psk-value"} {
			if strings.Contains(string(all)+err.Error(), secret) {
				t.Errorf("error holds %q: %s", secret, all)
			}
		}
	}
	err := c.Do(context.Background(), "GET", "/a", nil, nil)
	check(err)
	if strings.Contains(err.Error(), "access-token-value") {
		t.Error("error holds the token")
	}
	tokenStatus = 400
	c2 := serve(t, eta.Options{POS: &eta.POSCredentials{PreSharedKey: "psk-value"}}, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": echo, "error_description": echo})
	})
	_, err = c2.Token(context.Background())
	check(err)
}

func TestDoBodyPathAndSizeCap(t *testing.T) {
	var got string
	big := false
	c := serve(t, eta.Options{}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect/token" {
			tokenAnswer(w, "t", 3600)
			return
		}
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		if big {
			_, _ = w.Write([]byte(`"` + strings.Repeat("a", eta.MaxResponseBytes) + `"`))
			return
		}
		_, _ = io.WriteString(w, `{"a":1}`)
	})
	body := `{"d":"<&>  عربي"}`
	var out json.RawMessage
	if err := c.Do(context.Background(), "POST", "/a", []byte(body), &out); err != nil || got != body || string(out) != `{"a":1}` {
		t.Fatalf("%v sent %q got %s", err, got, out)
	}
	big = true
	if err := c.Do(context.Background(), "GET", "/a", nil, &out); !errors.Is(err, eta.ErrResponseTooLarge) {
		t.Errorf("oversized answer: %v", err)
	}
	if err := c.Do(context.Background(), "GET", "@evil.example/x", nil, nil); err == nil {
		t.Error("path without a slash accepted")
	}
}

func TestDoRawCapsTheAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect/token" {
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
			return
		}
		_, _ = w.Write(make([]byte, eta.MaxResponseBytes+1))
	}))
	defer srv.Close()
	c, err := eta.New(eta.Options{Endpoints: eta.Endpoints{Identity: srv.URL, API: srv.URL, Portal: srv.URL},
		ClientID: "cid", ClientSecret: "secret", MinInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.DoRaw(context.Background(), http.MethodGet, "/pdf", nil, "application/pdf"); !errors.Is(err, eta.ErrResponseTooLarge) {
		t.Errorf("%v", err)
	}
}

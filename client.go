// Package eta is the core shared by the Egyptian Tax Authority (ETA)
// packages: amounts, canonical serialization and the authenticated HTTP
// client. It has only been tested against fakes and official SDK samples.
package eta

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Environment names an ETA environment.
type Environment string

// Environments.
const (
	EnvPreprod    Environment = "preprod"
	EnvProduction Environment = "production"
)

// Endpoints holds the base URLs of an environment.
type Endpoints struct {
	Identity string // token endpoint host
	API      string
	Portal   string // public document viewer
}

// Endpoints returns the official base URLs, and false for an unknown name.
func (e Environment) Endpoints() (Endpoints, bool) {
	switch e {
	case EnvPreprod:
		return Endpoints{
			Identity: "https://id.preprod.eta.gov.eg",
			API:      "https://api.preprod.invoicing.eta.gov.eg",
			Portal:   "https://preprod.invoicing.eta.gov.eg",
		}, true
	case EnvProduction:
		return Endpoints{
			Identity: "https://id.eta.gov.eg",
			API:      "https://api.invoicing.eta.gov.eg",
			Portal:   "https://invoicing.eta.gov.eg",
		}, true
	}
	return Endpoints{}, false
}

// POSCredentials are the extra token request headers of a point of sale
// registered for e-receipts. Empty fields are not sent. ETA's FAQ says that
// neither posmodelframework nor presharedkey is mandatory: leave
// ModelFramework and PreSharedKey empty. Not confirmed against the real ETA.
type POSCredentials struct {
	Serial         string
	OSVersion      string
	ModelFramework string
	PreSharedKey   string
}

// Options configures a Client.
type Options struct {
	Environment Environment
	// Endpoints, when Identity or API is set, replaces the environment's URLs;
	// both must then be set, so that a test setup never half reaches ETA.
	Endpoints    Endpoints
	ClientID     string
	ClientSecret string
	POS          *POSCredentials // nil for taxpayer (ERP) authentication
	// HTTP defaults to a client with a 60 s timeout. A client without
	// CheckRedirect is copied and told not to follow redirects, which would
	// carry credentials elsewhere.
	HTTP *http.Client
	// MinInterval spaces API calls: 0 means 200 ms, negative disables.
	MinInterval time.Duration
	// SearchInterval spaces document searches, which ETA limits to about one
	// per 2 s: 0 means 2 s, negative disables.
	SearchInterval time.Duration
	// Now is the clock for token expiry, Retry-After dates and ClockSkew.
	Now func() time.Time
	// Language is sent as Accept-Language on API calls: "en" (the default) or
	// "ar".
	Language string
	// RootCAs replaces the system's trusted roots, for the test root of ETA's
	// pre-production environment (to keep the system's roots too, start from
	// x509.SystemCertPool). New refuses it for production and together with an
	// HTTP client that has its own Transport.
	RootCAs *x509.CertPool
	// Observe, when set, is called after every API request, including a
	// retried one, and never for the token request. It gets no headers and no
	// credentials, and the client's secrets and token are removed from what it
	// gets. Response bodies hold personal and tax data: protect whatever keeps
	// them. It runs on the calling goroutine and must be safe for concurrent
	// use.
	Observe func(Exchange)
}

// Exchange is one API request and its answer, as given to Options.Observe.
type Exchange struct {
	Method        string
	Path          string // as given to Do, with its query
	Status        int    // 0 when no answer arrived
	CorrelationID string // ETA's correlationId response header
	Duration      time.Duration
	Body          []byte // the response body; nil when it could not be read whole
}

const (
	defaultMinInterval    = 200 * time.Millisecond
	defaultSearchInterval = 2 * time.Second
	// MaxResponseBytes is the largest answer read; a longer one is an error.
	MaxResponseBytes = 16 << 20

	maxTokenBytes  = 1 << 20
	maxErrorBody   = 4 << 10
	maxRetryAfter  = 7 * 24 * time.Hour
	maxTokenLife   = 24 * time.Hour
	refreshEarlyBy = 5 * time.Minute
)

// ErrResponseTooLarge reports an answer longer than the client reads.
var ErrResponseTooLarge = errors.New("ETA response is too large")

// Client talks to the ETA identity service and APIs. It is safe for
// concurrent use; reuse it so that its token is cached.
type Client struct {
	endpoints   Endpoints
	clientID    string
	secret      string
	pos         *POSCredentials
	http        *http.Client
	minInterval time.Duration
	now         func() time.Time

	searchInterval time.Duration
	language       string
	observer       func(Exchange)

	mu      sync.Mutex
	token   string
	refresh time.Time // when the cached token is due for replacement
	flight  *tokenFlight
	slot    time.Time // start of the latest reserved API call
	search  time.Time // start of the latest reserved search

	skew      time.Duration // ETA's clock less ours
	skewKnown bool
}

// tokenFlight is one token request that concurrent callers wait for.
type tokenFlight struct {
	done      chan struct{}
	token     string
	err       error
	abandoned bool // the requesting caller's context ended
}

// New builds a client.
func New(o Options) (*Client, error) {
	ep := o.Endpoints
	if ep.Identity != "" || ep.API != "" {
		if ep.Identity == "" || ep.API == "" {
			return nil, errors.New("eta: override both the identity and the API endpoint")
		}
	} else {
		official, ok := o.Environment.Endpoints()
		if !ok {
			return nil, fmt.Errorf("eta: unknown environment %q", o.Environment)
		}
		if ep.Portal != "" {
			official.Portal = ep.Portal
		}
		ep = official
	}
	for _, u := range []*string{&ep.Identity, &ep.API} {
		p, err := url.Parse(*u)
		if err != nil || p.Host == "" || p.User != nil || (p.Scheme != "https" && p.Scheme != "http") {
			return nil, errors.New("eta: an endpoint must be an http(s) URL without credentials")
		}
		*u = strings.TrimRight(*u, "/")
	}
	language := o.Language
	switch language {
	case "":
		language = "en"
	case "en", "ar":
	default:
		return nil, fmt.Errorf("eta: language %q: use en or ar", language)
	}
	hc := http.Client{Timeout: 60 * time.Second}
	if o.HTTP != nil {
		hc = *o.HTTP
	}
	if o.RootCAs != nil {
		t, err := trusting(o, ep)
		if err != nil {
			return nil, err
		}
		hc.Transport = t
	}
	if hc.CheckRedirect == nil {
		hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	c := &Client{endpoints: ep, clientID: o.ClientID, secret: o.ClientSecret, http: &hc,
		minInterval: o.MinInterval, searchInterval: o.SearchInterval, now: o.Now,
		language: language, observer: o.Observe}
	if c.searchInterval == 0 {
		c.searchInterval = defaultSearchInterval
	}
	if o.POS != nil {
		pos := *o.POS
		c.pos = &pos
	}
	if c.minInterval == 0 {
		c.minInterval = defaultMinInterval
	}
	if c.now == nil {
		c.now = time.Now
	}
	return c, nil
}

// trusting builds a transport that trusts o.RootCAs only. A test root must
// never be trusted for production, by name or by address.
func trusting(o Options, ep Endpoints) (*http.Transport, error) {
	production, _ := EnvProduction.Endpoints()
	refused := o.Environment == EnvProduction
	for _, u := range []string{ep.Identity, ep.API} {
		for _, p := range []string{production.Identity, production.API} {
			refused = refused || sameHost(u, p)
		}
	}
	if refused {
		return nil, errors.New("eta: RootCAs is for test environments, not production")
	}
	if o.HTTP != nil && o.HTTP.Transport != nil {
		return nil, errors.New("eta: set RootCAs or an HTTP transport, not both")
	}
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("eta: RootCAs needs http.DefaultTransport to be an *http.Transport")
	}
	t := base.Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: o.RootCAs, MinVersion: tls.VersionTLS12}
	return t, nil
}

func sameHost(a, b string) bool {
	x, errA := url.Parse(a)
	y, errB := url.Parse(b)
	return errA == nil && errB == nil && strings.EqualFold(strings.TrimSuffix(x.Hostname(), "."), y.Hostname())
}

// ClockSkew is how far ETA's clock is ahead of Options.Now (negative: behind),
// from the Date header of the latest answer. ok is false until one has arrived.
// Date has whole seconds and the answer took time to arrive, so expect an
// error of a second or more. ETA refuses documents dated in the future.
func (c *Client) ClockSkew() (skew time.Duration, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.skew, c.skewKnown
}

func (c *Client) noteDate(resp *http.Response) {
	date, err := http.ParseTime(resp.Header.Get("Date"))
	if err != nil {
		return
	}
	skew := date.Sub(c.now().Truncate(time.Second))
	c.mu.Lock()
	c.skew, c.skewKnown = skew, true
	c.mu.Unlock()
}

// observe reports one API request. resp is nil when no answer arrived.
func (c *Client) observe(method, path, token string, started time.Time, resp *http.Response, body []byte) {
	if c.observer == nil {
		return
	}
	x := Exchange{Method: method, Path: c.redact(path, token), Duration: time.Since(started)}
	if resp != nil {
		x.Status = resp.StatusCode
		x.CorrelationID = c.redact(resp.Header.Get("correlationId"), token)
	}
	if body != nil {
		x.Body = []byte(c.redact(string(body), token))
	}
	c.observer(x)
}

// Endpoints returns the base URLs in use.
func (c *Client) Endpoints() Endpoints { return c.endpoints }

// Token returns a cached access token, requesting one when it is missing or
// within 5 minutes of expiry (half its lifetime for short-lived tokens).
// Concurrent callers share one request.
func (c *Client) Token(ctx context.Context) (string, error) {
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		c.mu.Lock()
		if c.token != "" && c.now().Before(c.refresh) {
			t := c.token
			c.mu.Unlock()
			return t, nil
		}
		if f := c.flight; f != nil {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-f.done:
			}
			if f.abandoned {
				continue
			}
			return f.token, f.err
		}
		f := &tokenFlight{done: make(chan struct{}), err: errors.New("ETA identity service: request failed")}
		c.flight = f
		c.mu.Unlock()
		c.runFlight(ctx, f)
		return f.token, f.err
	}
}

func (c *Client) runFlight(ctx context.Context, f *tokenFlight) {
	var refresh time.Time
	defer func() {
		c.mu.Lock()
		if f.err == nil {
			c.token, c.refresh = f.token, refresh
		}
		c.flight = nil
		c.mu.Unlock()
		close(f.done)
	}()
	f.token, refresh, f.err = c.requestToken(ctx)
	f.abandoned = f.err != nil && ctx.Err() != nil
}

// requestToken asks for a token. Taxpayer systems send the credentials in a
// Basic header with scope InvoicingAPI; points of sale send them in the form
// with the POS headers. Neither has been confirmed against the real ETA.
func (c *Client) requestToken(ctx context.Context) (string, time.Time, error) {
	var zero time.Time
	if c.clientID == "" || c.secret == "" {
		return "", zero, &APIError{Status: http.StatusUnauthorized, Code: "missing_credentials",
			Message: "client ID and secret are required", Token: true}
	}
	form := url.Values{"grant_type": {"client_credentials"}}
	if c.pos == nil {
		form.Set("scope", "InvoicingAPI")
	} else {
		form.Set("client_id", c.clientID)
		form.Set("client_secret", c.secret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoints.Identity+"/connect/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", zero, c.clean(err)
	}
	if c.pos == nil {
		req.SetBasicAuth(c.clientID, c.secret)
	} else {
		for k, v := range map[string]string{"posserial": c.pos.Serial, "pososversion": c.pos.OSVersion,
			"posmodelframework": c.pos.ModelFramework, "presharedkey": c.pos.PreSharedKey} {
			if v != "" {
				req.Header.Set(k, v)
			}
		}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	started := c.now()
	resp, err := c.http.Do(req)
	if err != nil {
		return "", zero, fmt.Errorf("ETA identity service: %w", c.clean(err))
	}
	defer resp.Body.Close()
	c.noteDate(resp)
	body, err := readCapped(resp.Body, maxTokenBytes)
	if resp.StatusCode != http.StatusOK {
		ae := c.apiError(resp, body, "", err)
		ae.Token = true
		var oe struct {
			Error string `json:"error"`
			Desc  string `json:"error_description"`
		}
		if err == nil && json.Unmarshal(body, &oe) == nil && oe.Error != "" {
			ae.Code, ae.Message = c.redact(oe.Error, ""), c.redact(oe.Desc, "")
		}
		return "", zero, ae
	}
	if err != nil {
		return "", zero, fmt.Errorf("ETA identity service: %w", c.clean(err))
	}
	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tr); err != nil || tr.AccessToken == "" {
		return "", zero, errors.New("ETA identity service: unexpected token response")
	}
	life := time.Hour
	if tr.ExpiresIn > 0 {
		life = time.Duration(min(tr.ExpiresIn, int64(maxTokenLife/time.Second))) * time.Second
	}
	return tr.AccessToken, started.Add(life - min(refreshEarlyBy, life/2)), nil
}

// dropToken forgets the token only if it is still the one that was refused.
func (c *Client) dropToken(used string) {
	c.mu.Lock()
	if c.token == used {
		c.token = ""
	}
	c.mu.Unlock()
}

// Do sends an authenticated API request. path starts with "/" and is appended
// to the API endpoint; body is sent exactly as given (nil for none); a
// non-empty 2xx answer is decoded into out unless out is nil. A 401 drops the
// token and retries once. Other statuses return an *APIError.
func (c *Client) Do(ctx context.Context, method, path string, body []byte, out any) error {
	raw, err := c.DoRaw(ctx, method, path, body, "application/json")
	if err != nil {
		return err
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("ETA API: decode response: %w", err)
		}
	}
	return nil
}

// DoRaw is Do for answers that are not decoded, such as a PDF: it asks for the
// accept media type and returns the body, under the same MaxResponseBytes cap.
func (c *Client) DoRaw(ctx context.Context, method, path string, body []byte, accept string) ([]byte, error) {
	if !strings.HasPrefix(path, "/") {
		return nil, errors.New("eta: the path must start with /")
	}
	for attempt := 0; ; attempt++ {
		if err := c.throttle(ctx); err != nil {
			return nil, err
		}
		tok, err := c.Token(ctx)
		if err != nil {
			return nil, err
		}
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.endpoints.API+path, rd)
		if err != nil {
			return nil, c.clean(err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Accept", accept)
		req.Header.Set("Accept-Language", c.language)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		started := time.Now()
		resp, err := c.http.Do(req)
		if err != nil {
			c.observe(method, path, tok, started, nil, nil)
			return nil, fmt.Errorf("ETA API: %w", c.clean(err))
		}
		c.noteDate(resp)
		raw, readErr := readCapped(resp.Body, MaxResponseBytes)
		resp.Body.Close()
		whole := raw
		if readErr != nil {
			whole = nil // a cut body could end in half a secret
		}
		c.observe(method, path, tok, started, resp, whole)
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			c.dropToken(tok)
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return nil, c.apiError(resp, raw, tok, readErr)
		}
		if readErr != nil {
			return nil, fmt.Errorf("ETA API: %w", c.clean(readErr))
		}
		return raw, nil
	}
}

// readCapped reads at most limit bytes and fails if there are more.
func readCapped(r io.Reader, limit int) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if len(b) > limit {
		return b[:limit], ErrResponseTooLarge
	}
	return b, err
}

// throttle reserves the next call slot and waits for it or for ctx.
func (c *Client) throttle(ctx context.Context) error {
	return c.wait(ctx, &c.slot, c.minInterval)
}

// WaitSearch waits for the next document search slot (Options.SearchInterval),
// or for ctx. The search calls of this module use it; other calls are not
// slowed by it.
func (c *Client) WaitSearch(ctx context.Context) error {
	return c.wait(ctx, &c.search, c.searchInterval)
}

// wait spaces calls sharing a slot. It uses the real clock, not Options.Now.
func (c *Client) wait(ctx context.Context, slot *time.Time, interval time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if interval <= 0 {
		return nil
	}
	c.mu.Lock()
	prev := *slot
	start := time.Now()
	if next := prev.Add(interval); !prev.IsZero() && next.After(start) {
		start = next
	}
	*slot = start
	c.mu.Unlock()
	wait := time.Until(start)
	if wait <= 0 {
		return nil
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		if slot.Equal(start) {
			*slot = prev // give the slot back when nobody queued behind it
		}
		c.mu.Unlock()
		return ctx.Err()
	}
}

// redact removes the credentials and token from text that came from outside.
func (c *Client) redact(s, token string) string {
	secrets := []string{token, c.secret, url.QueryEscape(c.secret)}
	if c.secret != "" {
		secrets = append(secrets, base64.StdEncoding.EncodeToString([]byte(c.clientID+":"+c.secret)))
	}
	if c.pos != nil {
		secrets = append(secrets, c.pos.PreSharedKey)
	}
	for _, x := range secrets {
		// Anything shorter is no real secret and would mangle ordinary words.
		if len(x) >= 4 {
			s = strings.ReplaceAll(s, x, "[redacted]")
		}
	}
	return s
}

// clean replaces an error whose text holds a secret.
func (c *Client) clean(err error) error {
	if msg := err.Error(); c.redact(msg, "") != msg {
		return errors.New(c.redact(msg, ""))
	}
	return err
}

// apiError builds the error of a non-2xx answer. A body that was not read whole
// (readErr) is dropped: it could end in half a secret, which redact misses.
func (c *Client) apiError(resp *http.Response, raw []byte, token string, readErr error) *APIError {
	ae := &APIError{Status: resp.StatusCode, RetryAfter: retryAfter(resp.Header.Get("Retry-After"), c.now()),
		CorrelationID: c.redact(resp.Header.Get("correlationId"), token)}
	if readErr != nil {
		ae.Message = "the error body could not be read whole"
		return ae
	}
	var env struct {
		Error *ErrorDetail `json:"error"`
	}
	var d ErrorDetail
	if json.Unmarshal(raw, &env) == nil && env.Error != nil {
		d = *env.Error
	} else {
		var flat ErrorDetail
		if json.Unmarshal(raw, &flat) == nil && (flat.Code != "" || flat.Message != "") {
			d = flat
		}
	}
	clean := func(s string) string { return c.redact(s, token) }
	d = mapDetail(d, clean)
	ae.Code, ae.Message, ae.Target, ae.Details = d.Code, d.Message, d.Target, d.Details
	body := clean(string(raw))
	if len(body) > maxErrorBody {
		body = strings.ToValidUTF8(body[:maxErrorBody], "")
	}
	ae.Body = body
	return ae
}

func mapDetail(d ErrorDetail, f func(string) string) ErrorDetail {
	d.Code, d.Message, d.Target = f(d.Code), f(d.Message), f(d.Target)
	for i := range d.Details {
		d.Details[i] = mapDetail(d.Details[i], f)
	}
	return d
}

// retryAfter reads Retry-After as seconds or an HTTP date; 0 when absent,
// unreadable or already past. It is capped at 7 days.
func retryAfter(h string, now time.Time) time.Duration {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0
	}
	if n, err := strconv.ParseInt(h, 10, 64); err == nil {
		if n <= 0 {
			return 0
		}
		return time.Duration(min(n, int64(maxRetryAfter/time.Second))) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		return max(0, min(t.Sub(now), maxRetryAfter))
	}
	return 0
}

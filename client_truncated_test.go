package eta_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/i-ebraheem/go-eta"
)

// An error body cut in the middle of a secret cannot be redacted, so none of it
// is kept.
func TestCutErrorBodyIsDropped(t *testing.T) {
	const secret = "client-secret-value"
	for _, cut := range []string{"token", "api"} {
		t.Run(cut, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/connect/token" && cut == "api" {
					io.WriteString(w, `{"access_token":"access-token-value","expires_in":3600}`)
					return
				}
				body := "refused: " + secret[:12]
				w.Header().Set("Content-Length", strconv.Itoa(len(body)+100))
				w.Header().Set("Retry-After", "7")
				w.Header().Set("correlationId", "corr-1")
				w.WriteHeader(http.StatusInternalServerError)
				io.WriteString(w, body)
			}))
			defer srv.Close()
			c, err := eta.New(eta.Options{Endpoints: eta.Endpoints{Identity: srv.URL, API: srv.URL},
				ClientID: "cid", ClientSecret: secret, MinInterval: -1})
			if err != nil {
				t.Fatal(err)
			}
			err = c.Do(context.Background(), http.MethodGet, "/x", nil, nil)
			var ae *eta.APIError
			if !errors.As(err, &ae) {
				t.Fatal(err)
			}
			if ae.Status != 500 || ae.RetryAfter.Seconds() != 7 || ae.CorrelationID != "corr-1" || ae.Token != (cut == "token") {
				t.Errorf("status information lost: %+v", ae)
			}
			if ae.Body != "" || strings.Contains(err.Error(), secret[:6]) {
				t.Errorf("fragment kept: body %q, error %q", ae.Body, err)
			}
		})
	}
}

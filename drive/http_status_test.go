package drive

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestGoogleRequestPreservesVerifiedTemporaryStatus(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 408, 409, 412, 429, 500, 501, 502, 503, 504} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte("secret response data must not be logged"))
			}))
			defer srv.Close()
			c := New(srv.Client())
			c.base = srv.URL
			_, err := c.request(context.Background(), "/about", url.Values{})
			var statusErr *HTTPStatusError
			if !errors.As(err, &statusErr) || statusErr.Status != status {
				t.Fatalf("Google status lost: want=%d got=%v", status, err)
			}
			if strings.Contains(err.Error(), "secret response") {
				t.Fatal("remote provider response body leaked into diagnostics")
			}
			wantRetry := status == 408 || status == 429 || status == 500 || status == 502 || status == 503 || status == 504
			if TemporaryProviderFailure(err) != wantRetry {
				t.Fatalf("provider classification wrong, status=%d retry=%t", status, TemporaryProviderFailure(err))
			}
		})
	}
}

func TestProviderOutageMustBeTypedNotErrorText(t *testing.T) {
	if TemporaryProviderFailure(errors.New("Drive request failed (HTTP 503)")) {
		t.Fatal("unverified text was parsed into a privileged provider status")
	}
	if !TemporaryProviderFailure(fmt.Errorf("Z account enrollment: %w",
		&HTTPStatusError{Status: 503, Detail: "Drive request failed (HTTP 503)"})) {
		t.Fatal("a wrapped real provider status was discarded")
	}
}

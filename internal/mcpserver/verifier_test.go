package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

type refusingVerifier struct{ testVerifier }

func (refusingVerifier) VerifyToken(_ context.Context, tok string) (authz.Principal, error) {
	switch tok {
	case "limited":
		return authz.Principal{}, &iam.RateLimitError{RetryAfter: 90 * time.Second}
	case "elsewhere":
		return authz.Principal{}, iam.ErrNetworkNotAllowed
	}
	return authz.Principal{}, iam.ErrUnauthenticated
}

// TestVerifierRefusals (MCPA-4): a blocked address answers 429 with Retry-After and an agent token from outside its
// networks 403, as REST does; only a bad token is 401 invalid_token, which clients take for a revoked one.
func TestVerifierRefusals(t *testing.T) {
	srv := httptest.NewServer(Handler(Options{Sites: fakeSites{}, Engine: &fakeEngine{}, Auth: auth.New(refusingVerifier{}, nil)}))
	t.Cleanup(srv.Close)
	for tok, want := range map[string]int{"limited": http.StatusTooManyRequests, "elsewhere": http.StatusForbidden, "bad": http.StatusUnauthorized} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s: status %d, want %d", tok, resp.StatusCode, want)
		}
		if tok == "limited" && resp.Header.Get("Retry-After") != "90" {
			t.Errorf("limited: Retry-After %q, want 90", resp.Header.Get("Retry-After"))
		}
	}
}

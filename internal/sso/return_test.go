package sso

import (
	"errors"
	"fmt"
	"testing"

	"github.com/adnek-com/adnek/internal/egress"
)

func TestSafeReturn(t *testing.T) {
	for v, want := range map[string]bool{
		"/":                              true,
		"/sites/1?from=2026-01-01&q=a b": true,
		"/oauth/consent?client_id=x#top": true,
		"/%09/evil.example/":             false, // decoded path "/\t/…": a browser drops the tab
		"/\t/evil.example":               false,
		"/\n/evil.example":               false,
		"/\x7f/x":                        false,
		"/\\evil.example":                false,
		"/x\\y":                          false,
		"//evil.example":                 false,
		"/%2F%2Fevil.example":            false,
		"/%5Cevil.example":               false,
		"https://evil.example":           false,
		"javascript:alert(1)":            false,
		"evil.example":                   false,
		"":                               false,
		"/" + string(make([]byte, 2048)): false,
	} {
		if got := safeReturn(v) != ""; got != want {
			t.Errorf("safeReturn(%q) allowed = %v, want %v", v, got, want)
		}
	}
}

// idpError never echoes what the IdP sent (go-oidc puts response bodies into its errors).
func TestIdPErrorHidesBodies(t *testing.T) {
	for err, want := range map[error]string{
		errors.New("404 Not Found: <html>internal stack trace</html>"):         "the identity provider answered HTTP 404",
		errors.New("oidc: failed to decode provider discovery object: secret"): "the identity provider's answer could not be used",
		fmt.Errorf("read: %w", egress.ErrBodyTooLarge):                         "the identity provider's answer is larger than 1 MiB",
	} {
		if got := idpError(err); got != want {
			t.Errorf("idpError(%q) = %q, want %q", err, got, want)
		}
	}
}

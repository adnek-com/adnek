//go:build integration

package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/authz"
)

// Every owner is told when the raw data export destination is set up, changed or removed: who and which bucket,
// never the keys (TEN-1).
func TestDataExportOwnerNotice(t *testing.T) {
	h := newHarness(t)
	owner := h.login("owner@a.example")
	h.member("owner2@a.example", authz.RoleOwner, true)
	h.member("admin@a.example", authz.RoleAdmin, true)

	path := h.orgPath("/data-export")
	body := map[string]any{"enabled": true, "endpoint": "https://s3.example.com", "bucket": "raw-bkt",
		"access_key_id": "AKIDVALUE", "secret_access_key": "top-secret"}
	for _, step := range []struct {
		method, verb string
		body         any
		want         int
	}{
		{http.MethodPut, "set up", body, http.StatusOK},
		{http.MethodPut, "changed", body, http.StatusOK},
		{http.MethodDelete, "removed", nil, http.StatusNoContent},
	} {
		h.mail.got = nil
		h.expect(step.want, h.do(owner, step.method, path, step.body))
		var to []string
		for _, m := range h.mail.got {
			to = append(to, m.To)
			if m.Kind != "security" || !strings.Contains(m.Body, "owner@a.example "+step.verb+" the raw data export") ||
				!strings.Contains(m.Body, "raw-bkt at s3.example.com") ||
				strings.Contains(m.Body, "top-secret") || strings.Contains(m.Body, "AKIDVALUE") {
				t.Errorf("%s: mail = %+v", step.verb, m)
			}
		}
		if got := strings.Join(to, " "); len(to) != 2 || !strings.Contains(got, "owner@a.example") || !strings.Contains(got, "owner2@a.example") {
			t.Errorf("%s: recipients = %q, want both owners", step.verb, got)
		}
	}
}

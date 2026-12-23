//go:build integration

package api_test

import (
	"net/http"
	"strings"
	"testing"
)

// TEN-1: every owner is mailed about the export bucket, naming the org; the audit records the mails actually sent.
func TestDataExportOwnerMail(t *testing.T) {
	h := newHarness(t)
	owner := h.login("owner@a.example")
	path := h.orgPath("/data-export")
	body := map[string]any{"enabled": true, "endpoint": "https://s3.example.com", "bucket": "bkt", "access_key_id": "AK",
		"secret_access_key": "top-secret"}
	emailed := func() float64 { // of the newest data_export.saved event
		t.Helper()
		evs := h.expect(http.StatusOK, h.do(owner, http.MethodGet, h.orgPath("/audit-events?action=data_export.saved"), nil))["events"].([]any)
		return evs[0].(map[string]any)["details"].(map[string]any)["owners_emailed"].(float64)
	}
	h.expect(http.StatusOK, h.do(owner, http.MethodPut, path, body))
	m := h.mail.got[len(h.mail.got)-1]
	if m.To != "owner@a.example" || !strings.Contains(m.Body, "set up") || !strings.Contains(m.Body, "Org A") ||
		strings.Contains(m.Body, "top-secret") || emailed() != 1 {
		t.Fatalf("first save: emailed %v, %+v", emailed(), m)
	}
	h.mail.fail = true
	h.expect(http.StatusOK, h.do(owner, http.MethodPut, path, body))
	if n := emailed(); n != 0 {
		t.Errorf("SMTP down: owners_emailed = %v, want 0", n)
	}
}

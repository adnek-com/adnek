package api

import (
	"strings"
	"testing"
	"time"
)

func TestAuditCSVCell(t *testing.T) {
	for in, want := range map[string]string{
		"=1+1": "'=1+1", "+49 30": "'+49 30", "-2": "'-2", "@SUM(A1)": "'@SUM(A1)", "\tx": "'\tx", "\rx": "'\rx",
		"": "", "member.added": "member.added", "a=b": "a=b", "{\"a\":1}": "{\"a\":1}",
	} {
		if got := csvCell(in); got != want {
			t.Errorf("csvCell(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAuditCursor(t *testing.T) {
	at := time.Date(2026, 12, 31, 23, 59, 59, 999_999_000, time.UTC)
	gotAt, gotID, err := decodeAuditCursor(encodeAuditCursor(at, 42))
	if err != nil || !gotAt.Equal(at) || gotID != 42 {
		t.Errorf("round trip = %v %d %v", gotAt, gotID, err)
	}
	for _, bad := range []string{"", "!!", "MTIz", "YS5i", "MTIzLjA", "MTIzLi01"} { // "", "123", "a.b", "123.0", "123.-5"
		if _, _, err := decodeAuditCursor(bad); err == nil {
			t.Errorf("decodeAuditCursor(%q) accepted", bad)
		}
	}
}

func TestSanitizeDetails(t *testing.T) {
	got := sanitizeDetails(map[string]any{
		"token": "x", "Password": "x", "role": "admin", "tokens_revoked": 2.0,
		"error":  "auth failed for adkp_3zK9abcdefghijklmn and adk_legacy1234567",
		"nested": map[string]any{"secret": "x", "list": []any{"adks_aaaaaaaaaaaa", 1.0, "adkd_sharetoken123", "adke_eyJvIjox-fQ.c2ln_X"}},
		"long":   strings.Repeat("é", 400),
	})
	nested := got["nested"].(map[string]any)
	if got["token"] != "[redacted]" || got["Password"] != "[redacted]" || got["role"] != "admin" || got["tokens_revoked"] != 2.0 ||
		got["error"] != "auth failed for [redacted] and [redacted]" || nested["secret"] != "[redacted]" ||
		nested["list"].([]any)[0] != "[redacted]" || nested["list"].([]any)[2] != "[redacted]" || nested["list"].([]any)[3] != "[redacted]" || !strings.HasSuffix(got["long"].(string), "…") || len(got["long"].(string)) > 510 {
		t.Errorf("sanitized = %v", got)
	}
}

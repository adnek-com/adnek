package approval

import (
	"encoding/json"
	"testing"
)

// TestNarrowResult: a test send's answer keeps only kind, status and error of each delivery (never the recipient), an
// alert's list and a single delivery alike; other tools' answers are kept.
func TestNarrowResult(t *testing.T) {
	d := map[string]any{"kind": "email", "target": "alice@example.com", "status": "failed", "error": "no SMTP", "attempts": 1.0}
	want := `{"deliveries":[{"error":"no SMTP","kind":"email","status":"failed"}]}`
	for _, v := range []any{map[string]any{"deliveries": []any{d}}, d} {
		if b, _ := json.Marshal(NarrowResult(TestSendTool, v)); string(b) != want {
			t.Errorf("narrowed = %s", b)
		}
	}
	if b, _ := json.Marshal(NarrowResult("save_alert", d)); string(b) == want {
		t.Error("another tool's answer was narrowed")
	}
}

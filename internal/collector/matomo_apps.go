package collector

import (
	"strconv"
	"strings"
	"time"
)

// matomoTime parses Matomo's cdt (the time of a queued request, sent by the mobile SDKs): a UTC datetime
// "2006-01-02 15:04:05" (optionally with a fraction) or Unix seconds. It returns Unix ms for payload.TS, which applies
// the window of /api/event's ts (24 h back, future clamped to now; eventTime), or 0 (server time) when cdt is absent
// or not a time. Matomo itself needs token_auth only for times older than 24 hours, so this is the same window.
func matomoTime(cdt string) int64 {
	cdt = strings.TrimSpace(cdt)
	if cdt == "" {
		return 0
	}
	if sec, err := strconv.ParseInt(cdt, 10, 64); err == nil {
		if sec <= 0 {
			return 0
		}
		return sec * 1000
	}
	t, err := time.Parse("2006-01-02 15:04:05.999999999", cdt)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

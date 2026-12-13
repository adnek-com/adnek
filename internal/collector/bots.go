package collector

import (
	"strings"

	"github.com/adnek-com/adnek/internal/bots"
)

// Bot filtering (internal/bots: the embedded crawler-user-agents list plus heuristics). A bot request is dropped
// before its body is read. The Prometheus reason stays "bot" (dashboards and the drop-ratio alert match it); the
// per-site drop counts (drops.go, Settings › Tracking › Status) name the kind: bot_search, bot_ai, bot_preview,
// bot_monitor, bot_automation, bot_crawler or bot_no_ua. Link previews (Slack, WhatsApp, Facebook, ...) are bots:
// they fetch a page for a card, no person reads it.

// botReason returns the drop reason of a bot user agent ("bot_<kind>"), or "" for a browser or an app.
func botReason(ua string) string {
	if sdk, _, ok := strings.Cut(ua, " ("); ok && strings.HasPrefix(ua, "adnek-") {
		ua = sdk // app SDKs (adnek-<sdk>/<version> (<os>; <device>) <app id>/<version>): app ids and models are no bot marks
	}
	if kind := bots.Classify(ua); kind != "" {
		return "bot_" + kind
	}
	return ""
}

func isBot(ua string) bool { return botReason(ua) != "" }

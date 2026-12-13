package collector

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/bots"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

// Bot filtering (internal/bots: the embedded crawler-user-agents list plus heuristics). A bot request is dropped
// before its body is read. The Prometheus reason stays "bot" (dashboards and the drop-ratio alert match it); the
// per-site drop counts (drops.go, Settings › Tracking › Status) name the kind: bot_search, bot_ai, bot_preview,
// bot_monitor, bot_automation, bot_crawler or bot_no_ua. Link previews (Slack, WhatsApp, Facebook, ...) are bots:
// they fetch a page for a card, no person reads it.
//
// Dropped bot pageviews of websites are kept as bot hits (storeBotHits, docs/tracking/bots-and-ai.md): only bots that run
// JavaScript reach the tracker, so most crawlers show up only in server logs (serverlogs.go).

// botUA is the user agent the bot check reads: app SDKs (adnek-<sdk>/<version> (<os>; <device>) <app id>/<version>)
// only by their SDK token, as app ids and device models are no bot marks.
func botUA(ua string) string {
	if sdk, _, ok := strings.Cut(ua, " ("); ok && strings.HasPrefix(ua, "adnek-") {
		return sdk
	}
	return ua
}

// botReason returns the drop reason of a bot user agent ("bot_<kind>"), or "" for a browser or an app.
func botReason(ua string) string {
	if kind := bots.Classify(botUA(ua)); kind != "" {
		return "bot_" + kind
	}
	return ""
}

func isBot(ua string) bool { return botReason(ua) != "" }

// storeBotHits publishes the pageviews of a dropped bot request (ps, decoded but not validated) as bot hits: known
// websites only, page URLs on the site's hosts only, within the per-address rate limit. No IP and no user agent
// leave the collector, only the bot's name and category.
func (c *Collector) storeBotHits(r *http.Request, ps []payload) {
	name, cat := bots.Identify(botUA(r.UserAgent()))
	if cat == "" {
		return
	}
	now := c.o.Now().UTC()
	type hit struct {
		site sites.Site
		p    payload
	}
	var hits []hit
	for _, p := range ps {
		site, ok := c.o.Sites.Lookup(r.Context(), p.Site)
		if ok && site.Kind == sites.KindWebsite && p.Type == event.TypePageview && isHTTPURL(p.URL) && hostAllowed(site, p.URL) {
			hits = append(hits, hit{site, p})
		}
	}
	if len(hits) == 0 || !c.rate.take(clientKey(clientIP(r, c.o.TrustedProxies)), len(hits), now) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), publishTimeout)
	defer cancel()
	for _, h := range hits {
		status, _ := strconv.ParseUint(h.p.Props[event.PropStatus], 10, 16) // adnek('notfound'): 404
		raw := event.Raw{EventID: uuid.Must(uuid.NewV7()), OrgID: h.site.OrgID, SiteID: h.site.ID, Timestamp: now,
			Type: event.TypeBotHit, URL: stripParams(h.p.URL, h.site.PrivacySettings()),
			Bot: &event.BotHit{Name: name, Category: cat, Status: uint16(status), Source: event.BotSourceTracker}}
		if err := c.o.Publisher.Publish(ctx, raw); err != nil {
			c.o.Log.Error("publish bot hit failed", "site", h.site.ID, "err", err)
			return
		}
	}
}

// signedAgent returns the host of the AI agent that signed a request (Web Bot Auth: the Signature-Agent header,
// "https://chatgpt.com" or sig1="https://chatgpt.com"), or "" without one. The signature itself is not verified: a
// client that forges the header only marks its own visit as an agent's.
func signedAgent(v string) string {
	if v == "" {
		return ""
	}
	if _, after, ok := strings.Cut(v, "://"); ok {
		v = after
	} else if _, after, ok := strings.Cut(v, "="); ok {
		v = after
	}
	v = strings.Trim(v, "\" ")
	if i := strings.IndexAny(v, "/\":;, "); i >= 0 {
		v = v[:i]
	}
	v = strings.ToLower(v)
	if v == "" || len(v) > 64 || strings.Trim(v, "abcdefghijklmnopqrstuvwxyz0123456789.-") != "" {
		return "unknown"
	}
	return v
}

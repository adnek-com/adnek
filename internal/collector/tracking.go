package collector

// Tracking extensions: site search, page engagement + Web Vitals, content tracking, form and media analytics,
// cross-domain linking and pseudonymised user ids.

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/adnek-com/adnek/internal/clip"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/privacy"
	"github.com/adnek-com/adnek/internal/sites"
)

const (
	maxUserID = 200
	// maxEngagedMS caps the engaged time of one page_engagement event (the tracker sends at most this per page).
	maxEngagedMS = 30 * 60 * 1000
	// maxPageID bounds the page id of a page_engagement event (its name): the tracker sends the pageview time in
	// base 36. All engagement reports of one pageview carry it, so a report repeats the running total and reports
	// keep the largest per page id (semantic avg_time_on_page), not the sum.
	maxPageID = 16
	// xdMaxAge and xdMaxSkew bound the age of a cross-domain parameter's timestamp against the server clock: the
	// link is followed within seconds, the slack covers device clocks that are off by a few minutes.
	xdMaxAge  = 5 * time.Minute
	xdMaxSkew = 2 * time.Minute
	// maxFormMediaSeconds bounds the value of form and media events: seconds from a form's start, seconds of media watched.
	maxFormMediaSeconds = 24 * 60 * 60
)

// formFieldRe is a form field prop (event.PropField): "ms,hesitation,focuses,corrections,invalid,position", the
// hesitation empty when the field got no input.
var formFieldRe = regexp.MustCompile(`^\d{1,9},\d{0,9},\d{1,6},\d{1,6},\d{1,6},\d{1,6}$`)

// propScroll is the scroll depth prop of a page_engagement event: the deepest scroll of the page in % (0-100).
const propScroll = "scroll"

// vitalMax is the largest accepted value per Web Vital prop (ms; CLS unitless): beyond it the measurement is broken.
var vitalMax = map[string]float64{"lcp": 120_000, "inp": 60_000, "fcp": 120_000, "ttfb": 120_000, "cls": 100}

// validateExt checks the fields of the extension event types; it runs after the generic checks of validateOne.
func validateExt(p *payload) error {
	if utf8.RuneCountInString(p.UID) > maxUserID {
		return fmt.Errorf("uid must be at most %d characters", maxUserID)
	}
	if p.Type != event.TypeEngagement {
		p.Engaged = 0
	}
	switch p.Type {
	case event.TypeSearch:
		if strings.TrimSpace(p.Props[event.PropSearch]) == "" {
			return errors.New("type search needs props.search (the keyword)")
		}
	case event.TypeContentImpression, event.TypeContentInteraction:
		if strings.TrimSpace(p.Props[event.PropContentName]) == "" {
			return fmt.Errorf("type %s needs props.content_name", p.Type)
		}
	case event.TypeForm, event.TypeMedia:
		return validateFormMedia(p)
	case event.TypeEngagement:
		if math.IsNaN(p.Engaged) || p.Engaged < 0 || p.Engaged > maxEngagedMS {
			return fmt.Errorf("engaged must be 0-%d milliseconds", maxEngagedMS)
		}
		for k, v := range p.Props {
			if k == propScroll { // scroll depth in % (semantic avg_scroll_depth); a broken one is dropped, not the report
				if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 && f <= 100 {
					p.Props[k] = strconv.Itoa(int(math.Round(f)))
				} else {
					delete(p.Props, k)
				}
				continue
			}
			hi, ok := vitalMax[k]
			f, err := strconv.ParseFloat(v, 64)
			if !ok || err != nil || math.IsNaN(f) || f < 0 || f > hi {
				return fmt.Errorf("page_engagement props are Web Vitals only (lcp, inp, fcp, ttfb in ms, cls): bad %q", k)
			}
			p.Props[k] = strconv.FormatFloat(f, 'f', -1, 64)
		}
	}
	return nil
}

// validateFormMedia checks a form or media event: a known action, a value of 0-24 h in seconds, a media progress of
// 25, 50, 75 or 100; a malformed form field prop is dropped, not the event.
func validateFormMedia(p *payload) error {
	actions := event.FormActions
	if p.Type == event.TypeMedia {
		actions = event.MediaActions
	}
	action := p.Props[event.PropAction]
	if !slices.Contains(actions, action) {
		return fmt.Errorf("type %s needs props.action (%s)", p.Type, strings.Join(actions, ", "))
	}
	if p.Value < 0 || p.Value > maxFormMediaSeconds {
		return fmt.Errorf("type %s: value must be 0-%d seconds", p.Type, maxFormMediaSeconds)
	}
	if action == "progress" && !slices.Contains([]string{"25", "50", "75", "100"}, p.Props[event.PropProgress]) {
		return errors.New("media progress needs props.progress 25, 50, 75 or 100")
	}
	for k, v := range p.Props {
		if p.Type == event.TypeForm && strings.HasPrefix(k, event.PropField) && !formFieldRe.MatchString(v) {
			delete(p.Props, k)
		}
	}
	return nil
}

// withSearch returns the props of a pageview whose URL carries one of the site's search parameters with the
// keyword added as props.search (unless the event already names one); other events keep theirs.
func withSearch(p payload, site sites.Site, priv sites.Privacy) map[string]string {
	if p.Type != event.TypePageview || p.Props[event.PropSearch] != "" || site.SearchParams == "" {
		return p.Props
	}
	_, query, _ := strings.Cut(p.URL, "?")
	query, _, _ = strings.Cut(query, "#")
	kw := sites.SearchKeyword(query, site.SearchParams, priv)
	if kw == "" || len(p.Props) >= maxProps {
		return p.Props
	}
	props := maps.Clone(p.Props)
	if props == nil {
		props = map[string]string{}
	}
	props[event.PropSearch] = clip.Runes(kw, maxPropValue)
	return props
}

// crossDomainVID returns the visitor id carried by a fresh adnek_xd parameter ("<16 hex vid>.<unix seconds,
// base 36>", added by the tracker to links between the site's domains) in the page URL, if the site links domains
// (linked: its own cross_domain_linking, or cross-site visitors with consented ids) and the event has consent; else
// vid. The parameter itself is stripped from every stored URL (sites.DefaultExcludedQueryParams). The tracker on the
// landing page normally removes it before the first pageview and adopts the id itself; this covers landing pages
// tracked by other clients (Matomo snippets).
func crossDomainVID(vid uint64, rawURL string, consent, linked bool, now time.Time) uint64 {
	if !consent || !linked {
		return vid
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return vid
	}
	if id, ok := parseXD(u.Query().Get("adnek_xd"), now); ok {
		return id
	}
	return vid
}

// parseXD parses and checks the freshness of an adnek_xd value.
func parseXD(v string, now time.Time) (uint64, bool) {
	hexID, ts, ok := strings.Cut(v, ".")
	if !ok || !vidRe.MatchString(hexID) {
		return 0, false
	}
	sec, err := strconv.ParseInt(ts, 36, 64)
	if err != nil {
		return 0, false
	}
	at := time.Unix(sec, 0)
	if at.Before(now.Add(-xdMaxAge)) || at.After(now.Add(xdMaxSkew)) {
		return 0, false
	}
	id, err := strconv.ParseUint(hexID, 16, 64)
	return id, err == nil
}

// userID pseudonymises a user id (privacy.UserIDHash): only for events with consent on sites that keep user ids,
// and only with a server secret. A site that shares user ids across its org hashes per org (privacy.OrgUserIDHash).
// The raw id never leaves the collector.
func userID(key []byte, site sites.Site, raw string, consent bool, priv sites.Privacy) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !consent || !priv.UserIDEnabled || len(key) == 0 {
		return ""
	}
	if site.Identity != nil && site.Identity.UserIDs {
		return privacy.OrgUserIDHash(key, int64(site.Identity.OrgID), raw)
	}
	return privacy.UserIDHash(key, int64(site.ID), raw)
}

// matomoContent maps Matomo's content tracking parameters (c_n name, c_p piece, c_t target, c_i interaction) onto a
// content_impression or content_interaction event. It reports false when the request is no content request.
func matomoContent(q url.Values, p *payload, prop func(k, v string)) bool {
	if !q.Has("c_n") {
		return false
	}
	p.Type = event.TypeContentImpression
	if q.Get("c_i") != "" {
		p.Type = event.TypeContentInteraction
	}
	for _, kv := range [][2]string{{event.PropContentName, "c_n"}, {event.PropContentPiece, "c_p"}, {event.PropContentTarget, "c_t"}} {
		prop(kv[0], q.Get(kv[1]))
	}
	return true
}

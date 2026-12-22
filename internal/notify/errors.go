package notify

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/i18n"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Error tracking notifications: the alert condition new_error_group and the event webhook kind error_group. Both
// read the site's error groups (semantic.Engine.ErrorGroups behind the query limit, with the triage states).

// EventErrorGroup is the event webhook kind (EventWebhook.Events, Delivery.Event) of new and regressed error groups.
const EventErrorGroup = "error_group"

// maxListed is how many error groups one alert message lists; the rest is "and n more".
const maxListed = 10

// errorScanEvery is how often the job looks for new and regressed error groups for error_group webhooks; a scan reads
// errorScanWindow back, and the idempotency keys drop what an earlier scan queued. errorScanMax caps the groups one
// scan newly posts per site; the rest follow in later scans while they are in the window.
// ponytail: one 90-day exception query per site with such a webhook every 5 minutes; keep a scan watermark per site
// if that gets expensive.
const (
	errorScanEvery  = 5 * time.Minute
	errorScanWindow = time.Hour
	errorScanMax    = 20
)

// alerting reports whether g makes a new_error_group alert or an error_group webhook fire: new or regressed in the
// period, never ignored.
func alerting(g semantic.ErrorGroup) bool {
	return (g.New || g.Regressed) && g.State != sites.ErrorIgnored
}

// newGroups judges a new_error_group rule for period cur: the new and regressed groups of the period, most events
// first. The value is their number.
func (s *Service) newGroups(ctx context.Context, site sites.Site, cur Window) (float64, verdict, error) {
	if s.ErrorGroups == nil {
		return 0, verdict{}, errors.New("error groups are not available")
	}
	ids, err := s.members(ctx, site) // a group (of sites): its members' error groups
	if err != nil {
		return 0, verdict{}, err
	}
	var gs []semantic.ErrorGroup
	for _, id := range ids {
		all, err := s.ErrorGroups(ctx, site.OrgID, id, semantic.ErrorGroupQuery{From: cur.Start, To: cur.End, State: "all", Limit: 1000})
		if err != nil {
			return 0, verdict{}, err
		}
		for _, g := range all {
			if alerting(g) {
				gs = append(gs, g)
			}
		}
	}
	if len(ids) > 1 {
		slices.SortStableFunc(gs, func(a, b semantic.ErrorGroup) int { return cmp.Compare(b.Events, a.Events) })
	}
	return float64(len(gs)), verdict{holds: len(gs) > 0, groups: gs}, nil
}

// groupLine is one error group in an alert message.
type groupLine struct {
	Fingerprint string `json:"fingerprint"`
	Type        string `json:"type"`
	Message     string `json:"message"`
	Events      uint64 `json:"events"`
	Kind        string `json:"kind"` // new | regressed
	Release     string `json:"release"`
}

func groupLines(gs []semantic.ErrorGroup) ([]groupLine, int) {
	out := []groupLine{}
	for _, g := range gs[:min(len(gs), maxListed)] {
		kind := "new"
		if g.Regressed {
			kind = "regressed"
		}
		out = append(out, groupLine{Fingerprint: g.Fingerprint, Type: g.Type, Message: g.Message, Events: g.Events, Kind: kind, Release: g.LastRelease})
	}
	return out, max(len(gs)-maxListed, 0)
}

// text is a group's line in emails and chat messages: "TypeError: message · 3 events · new".
func (g groupLine) text(lang string) string {
	head := g.Type
	if g.Message != "" {
		head += ": " + g.Message
	}
	if r := []rune(head); len(r) > 160 {
		head = string(r[:160]) + "…"
	}
	kind := i18n.T(lang, "new")
	if g.Kind == "regressed" {
		kind = i18n.T(lang, "back after being resolved")
	}
	events := i18n.T(lang, "%d events", g.Events)
	if g.Events == 1 {
		events = i18n.T(lang, "1 event")
	}
	return head + " · " + events + " · " + kind
}

// errorGroupEvents queues error_group webhook deliveries for the new and regressed error groups of the last
// errorScanWindow, at most every errorScanEvery (the job calls it on every run). A delivery the hourly cap dropped is
// not offered again (s.errorDropped): later scans would drop and count it once more, or post it late after its drop
// was counted.
// ponytail: errorDropped lives in the process; after a restart a group still in the window is offered once more.
func (s *Service) errorGroupEvents(ctx context.Context, now time.Time) error {
	if s.Events == nil || s.ErrorGroups == nil || now.Sub(s.lastErrorScan) < errorScanEvery {
		return nil
	}
	s.lastErrorScan = now
	if s.errorDropped == nil {
		s.errorDropped = map[EventKey]time.Time{}
	}
	for k, at := range s.errorDropped { // a key is out of every later scan's window by then
		if now.Sub(at) > errorScanWindow {
			delete(s.errorDropped, k)
		}
	}
	ws, err := s.Events.ActiveEventWebhooks(ctx)
	if err != nil {
		return err
	}
	bySite := map[uint32][]EventWebhook{}
	for _, w := range ws {
		if slices.Contains(w.Events, EventErrorGroup) {
			bySite[w.SiteID] = append(bySite[w.SiteID], w)
		}
	}
	var ds []Delivery
	for siteID, hooks := range bySite {
		list, err := s.Sites.SitesByIDs(ctx, []uint32{siteID})
		if err != nil || len(list) == 0 || list[0].OrgID != hooks[0].OrgID {
			continue
		}
		site := list[0]
		gs, err := s.ErrorGroups(ctx, site.OrgID, site.ID, semantic.ErrorGroupQuery{From: now.Add(-errorScanWindow), To: now, State: "all", Limit: 1000})
		if err != nil {
			s.log().Error("error group webhooks: list failed", "org", site.OrgID, "site", site.ID, "err", err)
			continue
		}
		org, _ := s.orgName(ctx, site.OrgID, "en")
		var occ []occurrence
		for _, g := range gs {
			if !alerting(g) {
				continue
			}
			o := occurrence{Org: org, Site: site, At: g.LastSeen, Error: &g, Type: "error_group.new",
				Key: eventKey("error_group:%d:%s:new:%d", site.ID, g.Fingerprint, g.FirstSeen.UnixMilli()),
				URL: fmt.Sprintf("%s/sites/%d?from=%s&to=%s", strings.TrimRight(s.BaseURL, "/"), site.ID,
					g.FirstSeen.UTC().Format(time.DateOnly), now.UTC().Format(time.DateOnly))}
			if !g.Returned.IsZero() { // back after semantic.ErrorSilenceDays: new again, once per return
				o.Key = eventKey("error_group:%d:%s:returned:%d", site.ID, g.Fingerprint, g.Returned.UnixMilli())
			}
			if g.Regressed {
				o.Type, o.Key = "error_group.regressed", eventKey("error_group:%d:%s:regressed:%d", site.ID, g.Fingerprint, g.StateSince.UnixMilli())
			}
			occ = append(occ, o)
		}
		if len(occ) == 0 {
			continue
		}
		// Groups an earlier scan queued do not count toward errorScanMax: the rest of a burst follows in the next scans.
		ids, keys := make([]int64, len(hooks)), make([]string, len(occ))
		for i, w := range hooks {
			ids[i] = w.ID
		}
		for i, o := range occ {
			keys[i] = o.Key
		}
		queued, err := s.Events.QueuedEventKeys(ctx, site.OrgID, ids, keys)
		if err != nil {
			s.log().Error("error group webhooks: queued keys failed", "org", site.OrgID, "site", site.ID, "err", err)
			continue
		}
		n := 0
		for _, o := range occ {
			fresh := false
			for _, w := range hooks {
				if k := (EventKey{w.ID, o.Key}); !queued[k] && s.errorDropped[k].IsZero() {
					o.lang, fresh = w.ChannelLang, true
					ds = append(ds, o.delivery(w, w.ChannelKind, w.ChannelName, EventErrorGroup, now))
				}
			}
			if fresh {
				if n++; n == errorScanMax {
					break
				}
			}
		}
	}
	kept, err := queueEvents(ctx, s.Events, s.WebhookMaxPerHour, ds, now)
	if err != nil {
		return err
	}
	if len(kept) < len(ds) {
		in := map[EventKey]bool{}
		for _, d := range kept {
			in[EventKey{*d.WebhookID, d.IdempotencyKey}] = true
		}
		for _, d := range ds {
			if k := (EventKey{*d.WebhookID, d.IdempotencyKey}); !in[k] {
				s.errorDropped[k] = now
			}
		}
	}
	return nil
}

package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// The data-collection tools of P3 (MCP concept §7 Tracking-Integration, §9): update_privacy (tighten T1, shorten
// retention T2, loosen never: settings_url), update_tracking_config (T2), request_ingest_token (T2, the secret only on
// adnek's approval page) and delete_site (T2, to the trash).

const (
	updatePrivacyDescription = "Change a site's privacy settings (read them with get_site_state). Tightening that only stores less runs " +
		"after a confirmation (T1): no IP at all on, removed query parameters and referral exclusions added, URL rewrite rules appended, consent cookieless (from " +
		"optional), coarser location, fewer recordings, recordings masked, cross-domain linking, user ids, cross-site visitors or the " +
		"visitor log off. Tightening that drops events changes data collection: a person approves it in adnek (T2): respect DNT/GPC on, " +
		"excluded IPs or user agents added, allowed hosts removed, consent required, events without a key off. Shortening the retention " +
		"deletes older data (T2 too). Loosening anything (the opposite of the above, longer retention) and very broad exclusions (IP " +
		"ranges wider than /8 or /32 for IPv6, user agent patterns under 4 characters or matching ordinary browsers) are refused with " +
		"settings_url: only a person can do them in the web UI." + writeNote
	updateTrackingDescription = "Change how a website collects data: its first-party tracking host (served by adnek, on the site's own domain; " +
		"\"\" removes it), strict mode (events only via that host) and the heatmap sample. Changes data collection: a person approves it in adnek (T2). " +
		"A new host stays pending until a person verifies it by DNS TXT record in adnek (get_tracking_setup says so); then check it with " +
		"get_tracking_setup and verify_install." + writeNote
	requestIngestTokenDescription = "Ask for a server-side tracking token (a service token with only ingest:write on one site, for " +
		"POST /api/v1/ingest/events from your backend). A person approves it in adnek (T2, with a fresh sign-in) and sees the secret " +
		"there once; neither this result nor get_approval ever contains it. Tell the user to put it into the environment variable " +
		approval.IngestTokenEnv + " (e.g. .env, never committed); get_approval shows the token id once approved. Only as its own call " +
		"(not in apply_config_plan or propose)." + writeNote
	deleteSiteDescription = "Delete a website, app or group: it moves to the trash, hidden from every report, list and tool, and its " +
		"events are dropped (reason site_deleted). An owner or admin restores it within 30 days in Settings; then it and its data are " +
		"deleted for good. Needs sites:delete and a person's approval in adnek with a fresh sign-in (T2)." + writeNote
)

// ---- update_privacy

// UpdatePrivacyInput is the argument of update_privacy: the privacy settings of a site (sites.Privacy) and the site's
// own privacy switches. Omitted fields stay; lists are the complete new list.
type UpdatePrivacyInput struct {
	SiteID              uint32           `json:"site_id" jsonschema:"The website or app (site_id from list_sites)."`
	Preset              string           `json:"preset,omitempty" jsonschema:"Apply a compliance preset first (standard, cnil, strict_eu); the other fields then change its settings. Refused if it loosens anything."`
	RetentionMonths     *int             `json:"retention_months,omitempty" jsonschema:"Months to keep events: 6, 13, 25 or 37 (0 = forever). Shorter deletes older data (T2); longer is refused."`
	RespectDNT          *bool            `json:"respect_dnt,omitempty" jsonschema:"Drop requests that send Do Not Track or Global Privacy Control."`
	StoreIPNone         *bool            `json:"store_ip_none,omitempty" jsonschema:"Pass no IP address at all to processing (no location)."`
	ExcludedIPs         *[]string        `json:"excluded_ips,omitempty" jsonschema:"The complete list of IPs or CIDR ranges whose requests are dropped; may only add."`
	ExcludedUserAgents  *[]string        `json:"excluded_user_agents,omitempty" jsonschema:"The complete list of user agent substrings whose requests are dropped; may only add."`
	ExcludedQueryParams *[]string        `json:"excluded_query_params,omitempty" jsonschema:"The complete list of query parameters removed from URLs before storage; may only add."`
	AllowedHosts        *[]string        `json:"allowed_hosts,omitempty" jsonschema:"The complete list of extra hosts that may send events; may only remove."`
	ReferralExclusions  *[]string        `json:"referral_exclusions,omitempty" jsonschema:"The complete list of hosts that never count as referrer; may only add."`
	URLRules            *[]sites.URLRule `json:"url_rules,omitempty" jsonschema:"The complete list of URL rewrite rules ({pattern: RE2 regex on the part after the host, replacement}, applied in order before storage, e.g. ^/workouts/\\d+ to /workouts/:id); may only append rules at the end."`
	ConsentMode         *string          `json:"consent_mode,omitempty" jsonschema:"optional, cookieless or required; only from optional to cookieless, or to required (drops visits without consent: T2)."`
	LocationDetail      *string          `json:"location_detail,omitempty" jsonschema:"city, region or country; coarser only."`
	CrossDomain         *bool            `json:"cross_domain_linking,omitempty" jsonschema:"Cross-domain linking of consented visits; off only."`
	UserIDEnabled       *bool            `json:"user_id_enabled,omitempty" jsonschema:"Keep pseudonymised user ids; off only."`
	AcceptWithoutKey    *bool            `json:"accept_without_key,omitempty" jsonschema:"Accept events without a publishable key or ingest token; off only."`
	RecordingSampleRate *int             `json:"recording_sample_rate,omitempty" jsonschema:"Percent of consented visits recorded (1-100); lower only."`
	RecordingUnmaskText *bool            `json:"recording_unmask_text,omitempty" jsonschema:"Show page text in recordings; off only."`
	VisitorLogEnabled   *bool            `json:"visitor_log_enabled,omitempty" jsonschema:"Record individual visits (visits log, profiles); off only."`
	CrossSite           *bool            `json:"cross_site,omitempty" jsonschema:"Include the site in the organization's cross-site visitors; off only."`
	WriteOptions
}

// privacyView is what update_privacy changes: the site's privacy settings and its two privacy switches. Its fields are
// classified field by field (privacyRules); TestPrivacyRules fails for a field without a rule.
type privacyView struct {
	sites.Privacy
	VisitorLogEnabled bool `json:"visitor_log_enabled"`
	CrossSite         bool `json:"cross_site"`
}

// effect is what a change of one privacy field does (concept §9 and §12: tighten T1, tighten by dropping events T2,
// shorten retention T2, loosen T3).
type effect int

const (
	unchanged effect = iota
	tightens
	drops    // tightens by dropping events: a change of data collection (concept §3 principle 4, §12)
	shortens // deletes data that exists: retention
	loosens
)

// dropping turns a tightening rule into one whose tightening drops events.
func dropping(rule func(b, a any) effect) func(b, a any) effect {
	return func(b, a any) effect {
		if e := rule(b, a); e != tightens {
			return e
		}
		return drops
	}
}

// privacyRules classify a change of each privacyView field from before to after (both of the field's type).
var privacyRules = map[string]func(before, after any) effect{
	"retention_months": func(b, a any) effect {
		forever := func(m int) int { return cmpZero(m, 1<<30) }
		switch bm, am := forever(b.(int)), forever(a.(int)); {
		case am == bm:
			return unchanged
		case am < bm:
			return shortens
		}
		return loosens
	},
	"respect_dnt":           dropping(onTightens),
	"store_ip_none":         onTightens,
	"excluded_ips":          dropping(addTightens),
	"excluded_user_agents":  dropping(addTightens),
	"excluded_query_params": addTightens,
	"referral_exclusions":   addTightens,
	// URL rules appended at the end only store less: each rewrites the stripped URL the rules before it left, and a
	// rewrite can merge URLs, never split them. Removing, editing or reordering rules, or inserting one before another
	// (which can stop that one from matching), loosens.
	"url_rules": func(b, a any) effect {
		bl, al := b.([]sites.URLRule), a.([]sites.URLRule)
		switch {
		case slices.Equal(bl, al):
			return unchanged
		case len(al) > len(bl) && slices.Equal(bl, al[:len(bl)]):
			return tightens
		}
		return loosens
	},
	"allowed_hosts": dropping(func(b, a any) effect { return addTightens(a, b) }), // fewer hosts may send: tighter
	"consent_mode": func(b, a any) effect {
		switch bm, am := b.(string), a.(string); {
		case am == bm:
			return unchanged
		case am == sites.ConsentRequired:
			return drops // visits without consent are dropped; from cookieless that is also more detail for the rest
		case bm == sites.ConsentOptional && am == sites.ConsentCookieless:
			return tightens // every visit still counts, none keeps an id
		}
		return loosens // to optional, or from required to cookieless (counts visits without consent)
	},
	"location_detail": func(b, a any) effect {
		order := []string{sites.LocationCity, sites.LocationRegion, sites.LocationCountry}
		return ordered(slices.Index(order, b.(string)), slices.Index(order, a.(string)))
	},
	"cross_domain_linking": offTightens,
	"user_id_enabled":      offTightens,
	"accept_without_key":   dropping(offTightens), // events without a key are dropped (reason no_key)
	"recording_sample_rate": func(b, a any) effect {
		rate := func(r int) int { return cmpZero(r, sites.DefaultRecordingSampleRate) }
		return ordered(rate(a.(int)), rate(b.(int))) // fewer recorded: tighter
	},
	"recording_unmask_text": offTightens,
	"visitor_log_enabled":   offTightens,
	"cross_site":            offTightens,
}

// privacyReadOnly are the privacyView fields no one writes.
var privacyReadOnly = []string{"retention_ran_at"}

func cmpZero(v, zero int) int {
	if v == 0 {
		return zero
	}
	return v
}

// ordered: a higher value is tighter.
func ordered(b, a int) effect {
	switch {
	case a == b:
		return unchanged
	case a > b:
		return tightens
	}
	return loosens
}

func onTightens(b, a any) effect {
	switch {
	case a.(bool) == b.(bool):
		return unchanged
	case a.(bool):
		return tightens
	}
	return loosens
}

func offTightens(b, a any) effect { return onTightens(a, b) }

// addTightens: a list that only grows tightens (more is excluded); one that loses an entry loosens. Entries compare
// trimmed and case-insensitively.
func addTightens(b, a any) effect {
	bl, al := b.([]string), a.([]string)
	has := func(l []string, v string) bool {
		return slices.ContainsFunc(l, func(x string) bool { return strings.EqualFold(strings.TrimSpace(x), strings.TrimSpace(v)) })
	}
	for _, v := range bl {
		if !has(al, v) {
			return loosens
		}
	}
	for _, v := range al {
		if !has(bl, v) {
			return tightens
		}
	}
	return unchanged
}

// classifyPrivacy returns the effect of each changed field from before to after, by JSON field name.
func classifyPrivacy(before, after privacyView) map[string]effect {
	out := map[string]effect{}
	eachPrivacyField(before, after, func(name string, b, a any) {
		if rule := privacyRules[name]; rule != nil {
			if e := rule(b, a); e != unchanged {
				out[name] = e
			}
		}
	})
	return out
}

// eachPrivacyField calls f with the JSON name and both values of every privacyView field (the embedded settings
// flattened, read-only fields left out).
func eachPrivacyField(before, after privacyView, f func(name string, b, a any)) {
	for _, fd := range fieldsOf(before.Privacy, after.Privacy) {
		if !slices.Contains(privacyReadOnly, fd.Field) {
			f(fd.Field, fd.Before, fd.After)
		}
	}
	f("visitor_log_enabled", before.VisitorLogEnabled, after.VisitorLogEnabled)
	f("cross_site", before.CrossSite, after.CrossSite)
}

func planPrivacy(t tools, ctx context.Context, p authz.Principal, in UpdatePrivacyInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.SitesManage, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	if t.o.State == nil {
		return plan{}, errors.New("privacy settings are not available")
	}
	pr, err := t.o.State.GetPrivacy(ctx, s.OrgID, s.ID)
	if err != nil {
		slog.ErrorContext(ctx, "get privacy", "err", err)
		return plan{}, unavailable("could not read the privacy settings")
	}
	pr.RetentionRanAt = nil
	before := privacyView{Privacy: pr, VisitorLogEnabled: s.VisitorLogEnabled, CrossSite: s.CrossSite}
	after := before
	if in.Preset != "" {
		c, ok := sites.PresetByID(in.Preset)
		if !ok {
			return plan{}, errors.New("preset must be standard, cnil or strict_eu")
		}
		after.ApplyPreset(c)
	}
	set(&after.RetentionMonths, in.RetentionMonths)
	set(&after.RespectDNT, in.RespectDNT)
	set(&after.StoreIPNone, in.StoreIPNone)
	set(&after.ExcludedIPs, in.ExcludedIPs)
	set(&after.ExcludedUserAgents, in.ExcludedUserAgents)
	set(&after.ExcludedQueryParams, in.ExcludedQueryParams)
	set(&after.AllowedHosts, in.AllowedHosts)
	set(&after.ReferralExclusions, in.ReferralExclusions)
	set(&after.URLRules, in.URLRules)
	set(&after.ConsentMode, in.ConsentMode)
	set(&after.LocationDetail, in.LocationDetail)
	set(&after.CrossDomain, in.CrossDomain)
	set(&after.UserIDEnabled, in.UserIDEnabled)
	set(&after.AcceptWithoutKey, in.AcceptWithoutKey)
	set(&after.RecordingSampleRate, in.RecordingSampleRate)
	set(&after.RecordingUnmaskText, in.RecordingUnmaskText)
	set(&after.VisitorLogEnabled, in.VisitorLogEnabled)
	set(&after.CrossSite, in.CrossSite)
	effects := classifyPrivacy(before, after)
	if len(effects) == 0 {
		return plan{}, errors.New("nothing to change: pass at least one setting that differs from the current one (get_site_state)")
	}
	var loose []string
	tier := T1
	for name, e := range effects {
		switch e {
		case loosens:
			loose = append(loose, name)
		case shortens, drops:
			tier = T2
		}
	}
	if len(loose) > 0 {
		slices.Sort(loose)
		return plan{}, deniedError("this loosens privacy (" + strings.Join(loose, ", ") + "): only a person can do that, in the web UI at " +
			t.settingsURL("privacy", s.ID))
	}
	if broad := tooBroad(before.Privacy, after.Privacy); len(broad) > 0 {
		return plan{}, deniedError("excluding " + strings.Join(broad, ", ") + " is too broad (it would drop most of the traffic): only a " +
			"person can add such an exclusion, in the web UI at " + t.settingsURL("privacy", s.ID))
	}
	var fields []approval.Field
	eachPrivacyField(before, after, func(name string, b, a any) {
		if effects[name] != unchanged {
			fields = append(fields, approval.Field{Field: name, Before: b, After: a})
		}
	})
	patch := map[string]any{}
	sitePatch := map[string]any{}
	for _, f := range fields {
		switch f.Field {
		case "visitor_log_enabled", "cross_site":
			sitePatch[f.Field] = f.After
		default:
			patch[f.Field] = f.After
		}
	}
	pl := plan{tier: tier, orgID: s.OrgID, summary: privacySummary(s, effects),
		change: approval.Change{Perm: authz.SitesManage, Destructive: effects["retention_months"] == shortens, Diff: approval.Diff{Action: "update", Object: "privacy",
			Label: s.Name, SiteID: s.ID, Fields: fields}}}
	if len(patch) > 0 {
		pl.change.Requests = append(pl.change.Requests, approval.Request{Method: http.MethodPatch, Path: siteBase(s) + "/privacy", Body: jsonBody(patch)})
	}
	if len(sitePatch) > 0 {
		pl.change.Requests = append(pl.change.Requests, approval.Request{Method: http.MethodPatch, Path: siteBase(s), Body: jsonBody(sitePatch)})
	}
	return pl, nil
}

func privacySummary(s sites.Site, effects map[string]effect) string {
	names := make([]string, 0, len(effects))
	for n := range effects {
		names = append(names, n)
	}
	slices.Sort(names)
	verb := "Tighten"
	if slices.Contains(slices.Collect(maps.Values(effects)), drops) {
		verb = "Change data collection (more events are dropped) and tighten"
	}
	if effects["retention_months"] == shortens {
		verb = "Shorten the retention (older events are deleted) and tighten"
	}
	return fmt.Sprintf("%s the privacy settings of %s: %s", verb, s.Name, strings.Join(names, ", "))
}

// Bounds of an exclusion update_privacy may add (concept §12, after the review of P3): wider IP ranges and shorter or
// browser-wide user agent patterns would drop most visitors, so only a person adds them.
const (
	minExcludedV4Bits = 8
	minExcludedV6Bits = 32
	minUAPattern      = 4
)

// browserUAs are user agents of common browsers: an added pattern that matches one of them excludes people, not bots.
var browserUAs = []string{
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15",
	"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1",
	"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36",
	"Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0",
}

// tooBroad lists the excluded IPs and user agents after adds that are too broad for an agent to add.
func tooBroad(before, after sites.Privacy) []string {
	var out []string
	for _, v := range added(before.ExcludedIPs, after.ExcludedIPs) {
		p, err := sites.ParseIPRange(v)
		if err == nil && (p.Addr().Is4() && p.Bits() < minExcludedV4Bits || p.Addr().Is6() && p.Bits() < minExcludedV6Bits) {
			out = append(out, p.String())
		}
	}
	for _, v := range added(before.ExcludedUserAgents, after.ExcludedUserAgents) {
		low := strings.ToLower(v)
		if utf8.RuneCountInString(v) < minUAPattern || slices.ContainsFunc(browserUAs, func(ua string) bool { return strings.Contains(strings.ToLower(ua), low) }) {
			out = append(out, strconv.Quote(v))
		}
	}
	return out
}

// added returns the entries of after that before lacks (trimmed, case-insensitive, as addTightens compares them).
func added(before, after []string) []string {
	var out []string
	for _, v := range after {
		if v = strings.TrimSpace(v); v != "" && !slices.ContainsFunc(before, func(x string) bool { return strings.EqualFold(strings.TrimSpace(x), v) }) {
			out = append(out, v)
		}
	}
	return out
}

// set sets *dst to *v when v is not nil.
func set[T any](dst *T, v *T) {
	if v != nil {
		*dst = *v
	}
}

// ---- update_tracking_config

// UpdateTrackingInput is the argument of update_tracking_config.
type UpdateTrackingInput struct {
	SiteID             uint32  `json:"site_id" jsonschema:"The website or app (site_id from list_sites)."`
	TrackingHost       *string `json:"tracking_host,omitempty" jsonschema:"First-party tracking host on the site's own domain, e.g. adnek.example.com; \"\" removes it (and strict mode)."`
	TrackingHostStrict *bool   `json:"tracking_host_strict,omitempty" jsonschema:"true: accept the site's events only via tracking_host."`
	HeatmapSample      *int    `json:"heatmap_sample,omitempty" jsonschema:"Websites: percent of page loads that capture heatmap data (1-100)."`
	WriteOptions
}

type trackingDiff struct {
	TrackingHost       string `json:"tracking_host"`
	TrackingHostStrict bool   `json:"tracking_host_strict"`
	HeatmapSample      int    `json:"heatmap_sample"`
}

func planTracking(t tools, ctx context.Context, p authz.Principal, in UpdateTrackingInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.SitesManage, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	if s.Kind == sites.KindGroup {
		return plan{}, errors.New("a group collects no data: change its websites and apps")
	}
	before := trackingDiff{TrackingHost: s.TrackingHost, TrackingHostStrict: s.TrackingHostStrict, HeatmapSample: s.HeatmapSample}
	after := before
	set(&after.TrackingHost, in.TrackingHost)
	set(&after.TrackingHostStrict, in.TrackingHostStrict)
	set(&after.HeatmapSample, in.HeatmapSample)
	if after.TrackingHost == "" && in.TrackingHost != nil {
		after.TrackingHostStrict = false // removing the host turns strict mode off (as the REST API does)
	}
	if after == before {
		return plan{}, errors.New("nothing to change: pass a setting that differs from the current one (get_tracking_setup)")
	}
	patch := api.SitePatch{TrackingHost: in.TrackingHost, TrackingHostStrict: in.TrackingHostStrict, HeatmapSample: in.HeatmapSample}
	return plan{tier: T2, orgID: s.OrgID, summary: "Change how " + s.Name + " collects data (tracking host, strict mode, heatmap sample)",
		change: approval.Change{Perm: authz.SitesManage, Diff: approval.Diff{Action: "update", Object: "tracking", Label: s.Name, SiteID: s.ID,
			Fields: fieldsOf(before, after)}, Requests: []approval.Request{{Method: http.MethodPatch, Path: siteBase(s), Body: jsonBody(patch)}}},
	}, nil
}

// ---- request_ingest_token

// RequestIngestTokenInput is the argument of request_ingest_token.
type RequestIngestTokenInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website or app whose events your backend sends (site_id from list_sites)."`
	Name   string `json:"name,omitempty" jsonschema:"A name for the token, e.g. Next.js backend (1-100 characters; default Server-side tracking)."`
	WriteOptions
}

func planIngestToken(t tools, ctx context.Context, p authz.Principal, in RequestIngestTokenInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.SitesManage, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	if s.Kind == sites.KindGroup {
		return plan{}, errors.New("a group receives no events: ask for a token of one of its websites or apps")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = api.IngestServiceAccount
	}
	if len([]rune(name)) > 100 {
		return plan{}, errors.New("name may have at most 100 characters")
	}
	type token struct {
		Name           string   `json:"name"`
		Scopes         []string `json:"scopes"`
		ServiceAccount string   `json:"service_account"`
		EnvVar         string   `json:"env_var"`
	}
	return plan{tier: T2, orgID: s.OrgID, summary: "Create an ingest token for " + s.Name + ": the approver sees the secret once in adnek and " +
		"puts it into " + approval.IngestTokenEnv + "; get_approval then shows the token id, never the secret",
		change: approval.Change{Perm: authz.SitesManage, IngestToken: &approval.IngestToken{SiteID: s.ID, Name: name},
			Diff: approval.Diff{Action: "create", Object: "ingest_token", Label: name, SiteID: s.ID, Fields: fieldsOf(nil, token{Name: name,
				Scopes: []string{string(authz.IngestWrite)}, ServiceAccount: api.IngestServiceAccount, EnvVar: approval.IngestTokenEnv})}},
	}, nil
}

// ---- delete_site

// DeleteSiteInput is the argument of delete_site.
type DeleteSiteInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	WriteOptions
}

func planDeleteSite(t tools, ctx context.Context, p authz.Principal, in DeleteSiteInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.SitesDelete, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	if s.All {
		return plan{}, errors.New("the automatic group of all websites and apps cannot be deleted")
	}
	type site struct {
		Name   string `json:"name"`
		Domain string `json:"domain,omitempty"`
		Kind   string `json:"kind"`
	}
	type confirm struct {
		ConfirmName string `json:"confirm_name"`
	}
	return plan{tier: T2, orgID: s.OrgID, summary: "Move " + s.Name + " to the trash (restorable for 30 days)",
		change: approval.Change{Perm: authz.SitesDelete, Destructive: true, Diff: approval.Diff{Action: "delete", Object: "site", Label: s.Name,
			SiteID: s.ID, Fields: append(removed(site{Name: s.Name, Domain: s.Domain, Kind: s.Kind}),
				approval.Field{Field: "trash", After: "restorable for 30 days, then deleted with its data"})},
			Requests: []approval.Request{{Method: http.MethodPost, Path: siteBase(s) + "/trash", Body: jsonBody(confirm{s.Name})}}},
	}, nil
}

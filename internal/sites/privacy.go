package sites

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Privacy limits (mirrored by CHECK constraints on the sites table).
const (
	MaxExcludedIPs         = 100
	MaxExcludedUserAgents  = 50
	MaxExcludedQueryParams = 50
	MaxAllowedHosts        = 50
	MaxReferralExclusions  = 50
	MaxURLRules            = 20
	maxURLRuleText         = 200 // pattern and replacement, characters
	maxUAPattern           = 200
	maxParamName           = 100
)

// RetentionChoices are the allowed retention periods in months; 0 keeps data forever.
var RetentionChoices = []int{0, 6, 13, 25, 37}

// DefaultRetentionMonths is the retention of new sites.
const DefaultRetentionMonths = 25

// DefaultExcludedQueryParams are stripped from every tracked URL and referrer, in addition to a site's own list.
var DefaultExcludedQueryParams = []string{
	"email", "e-mail", "mail", "token", "access_token", "auth", "password", "pass", "pwd", "key", "apikey",
	"api_key", "session", "sessionid", "sid", "code", "otp", "phone", "tel",
	"adnek_xd",    // cross-domain linking parameter: read by tracker and collector, never stored
	"adnek_debug", // debug mode of the tracker (docs/tracking/README.md#troubleshooting)
}

// ErrInvalidPrivacy wraps every Privacy.Validate error.
var ErrInvalidPrivacy = errors.New("invalid privacy settings")

// Privacy is a site's privacy and data-retention configuration. The collector applies it per request from
// the in-memory registry; the worker's retention job deletes events older than RetentionMonths.
type Privacy struct {
	RetentionMonths     int       `json:"retention_months" enum:"0,6,13,25,37" doc:"Events older than this many months are deleted daily; 0 keeps them forever."`
	RespectDNT          bool      `json:"respect_dnt" doc:"Drop requests that send Do Not Track (DNT: 1) or Global Privacy Control (Sec-GPC: 1)."`
	StoreIPNone         bool      `json:"store_ip_none" doc:"Pass no IP address at all to processing, not even the anonymised one. Location reports stay empty."`
	ExcludedIPs         []string  `json:"excluded_ips" nullable:"false" maxItems:"100" doc:"IP addresses or CIDR ranges whose requests are dropped, e.g. 203.0.113.7 or 10.0.0.0/8."`
	ExcludedUserAgents  []string  `json:"excluded_user_agents" nullable:"false" maxItems:"50" doc:"Requests whose user agent contains one of these strings (case-insensitive) are dropped."`
	ExcludedQueryParams []string  `json:"excluded_query_params" nullable:"false" maxItems:"50" doc:"Query parameter names (case-insensitive) removed from page URLs and referrers before storage, in addition to the defaults. utm_* and mtm_* cannot be removed."`
	AllowedHosts        []string  `json:"allowed_hosts" nullable:"false" maxItems:"50" doc:"Extra host names whose pages may send events for this site (each with its subdomains), e.g. a staging host or localhost. The site domain and its subdomains are always allowed; events from other hosts are dropped."`
	ReferralExclusions  []string  `json:"referral_exclusions" nullable:"false" maxItems:"50" doc:"Host names (each with its subdomains) that never count as a referrer of this site, e.g. checkout.stripe.com or accounts.google.com: a visit arriving from them is direct. Referrers on the site's own (registrable) domain and its allowed hosts never count anyway."`
	URLRules            []URLRule `json:"url_rules" nullable:"false" maxItems:"20" doc:"Rewrite rules applied in order to page URLs, referrers and link targets before storage, e.g. ^/workouts/\\d+ to /workouts/:id, so ids and names in paths are never stored. Each rewrites the part after the host (path, query and fragment) after the removed query parameters are gone."`
	// RetentionRanAt is read-only: when the retention job last finished for the site.
	RetentionRanAt *time.Time `json:"retention_ran_at" readOnly:"true" doc:"When the daily retention job last finished for this site; null if it has not run."`
	ConsentMode    string     `json:"consent_mode" enum:"optional,cookieless,required" doc:"optional: cookieless counting, and visitors who consent get a persistent visitor id; cookieless: never a persistent id, consent is ignored; required: events without consent are dropped (use data-require-consent in the snippet). See docs/privacy-and-compliance.md."`
	LocationDetail string     `json:"location_detail" enum:"city,region,country" doc:"Finest location stored for new visits: city, region or country only."`
	// CrossDomain and UserIDEnabled are the tracking extensions' privacy switches;
	// both apply only to events sent with consent.
	CrossDomain   bool `json:"cross_domain_linking" doc:"Continue consented visits across the site's domains: the tracker adds a short-lived visitor parameter (adnek_xd) to links to the site domain and allowed hosts. Cookieless visits continue across them without it."`
	UserIDEnabled bool `json:"user_id_enabled" doc:"Keep user ids sent with adnek('setUserId') on events with consent, pseudonymised (HMAC-SHA256 with the server secret, per site); the raw id is never stored."`
	// AcceptWithoutKey: events without a publishable key or ingest token are accepted (keys.go).
	AcceptWithoutKey bool `json:"accept_without_key" doc:"Accept events that carry neither a publishable key (adkw_…) nor an ingest token. Off: such events are dropped (reason no_key) on every tracking endpoint, so only integrations with a key or token reach the site."`
	// Session recordings (feature recordings, docs/tracking/recordings.md): they always need consent.
	RecordingSampleRate int  `json:"recording_sample_rate" minimum:"0" maximum:"100" doc:"Share of consented visits recorded when the recordings feature is on, in percent (1-100); 0 means the default, 10."`
	RecordingUnmaskText bool `json:"recording_unmask_text" doc:"Show page text in recordings. Off (default): every text is replaced by asterisks. Input values are always masked; elements marked data-adnek-mask stay masked and data-adnek-block are never recorded."`
}

// URLRule rewrites the matches of Pattern in a URL's path, query and fragment (Privacy.RewriteURL).
type URLRule struct {
	Pattern     string `json:"pattern" minLength:"1" maxLength:"200" doc:"RE2 regular expression matched against the part of the URL after the host, e.g. ^/workouts/\\d+ (anchor with ^ for the path start)."`
	Replacement string `json:"replacement" maxLength:"200" doc:"Replaces every match; $1 or ${name} insert a group, e.g. /workouts/:id."`
}

// DefaultRecordingSampleRate is the share of consented visits recorded, in percent, when a site sets none.
const DefaultRecordingSampleRate = 10

// Consent modes (Privacy.ConsentMode, docs/privacy-and-compliance.md).
const (
	ConsentOptional   = "optional"
	ConsentCookieless = "cookieless"
	ConsentRequired   = "required"
)

// Location detail levels (Privacy.LocationDetail).
const (
	LocationCity    = "city"
	LocationRegion  = "region"
	LocationCountry = "country"
)

// ErrSiteNotFound means the site does not exist in the given org.
var ErrSiteNotFound = errors.New("site not found")

// PrivacySettings returns the site's privacy settings, or the defaults when they were not loaded.
func (s Site) PrivacySettings() Privacy {
	if s.Privacy != nil {
		return *s.Privacy
	}
	return DefaultPrivacy()
}

// DefaultPrivacy returns the settings of a new site.
func DefaultPrivacy() Privacy {
	return Privacy{RetentionMonths: DefaultRetentionMonths, RespectDNT: true,
		ExcludedIPs: []string{}, ExcludedUserAgents: []string{}, ExcludedQueryParams: []string{}, AllowedHosts: []string{},
		ReferralExclusions: []string{}, URLRules: []URLRule{}, ConsentMode: ConsentOptional, LocationDetail: LocationCity,
		RecordingSampleRate: DefaultRecordingSampleRate, AcceptWithoutKey: true}
}

// Validate normalises the lists in place (trimmed, empty entries and duplicates dropped, user agents and
// parameter names lower-cased, IPs as canonical prefixes) and checks all fields; errors wrap ErrInvalidPrivacy.
func (p *Privacy) Validate() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidPrivacy, fmt.Sprintf(format, a...))
	}
	if !slices.Contains(RetentionChoices, p.RetentionMonths) {
		return bad("retention_months must be one of 0, 6, 13, 25 or 37")
	}
	p.ConsentMode, p.LocationDetail = cmp.Or(p.ConsentMode, ConsentOptional), cmp.Or(p.LocationDetail, LocationCity)
	if !slices.Contains([]string{ConsentOptional, ConsentCookieless, ConsentRequired}, p.ConsentMode) {
		return bad("consent_mode must be optional, cookieless or required")
	}
	if !slices.Contains([]string{LocationCity, LocationRegion, LocationCountry}, p.LocationDetail) {
		return bad("location_detail must be city, region or country")
	}
	if p.RecordingSampleRate = cmp.Or(p.RecordingSampleRate, DefaultRecordingSampleRate); p.RecordingSampleRate < 1 || p.RecordingSampleRate > 100 {
		return bad("recording_sample_rate must be 1-100")
	}
	ips, err := normalize(p.ExcludedIPs, MaxExcludedIPs, "excluded_ips", func(s string) (string, error) {
		pfx, err := ParseIPRange(s)
		if err != nil {
			return "", err
		}
		return pfx.String(), nil
	})
	if err != nil {
		return err
	}
	uas, err := normalize(p.ExcludedUserAgents, MaxExcludedUserAgents, "excluded_user_agents", func(s string) (string, error) {
		if utf8.RuneCountInString(s) > maxUAPattern {
			return "", fmt.Errorf("%q is longer than %d characters", s, maxUAPattern)
		}
		return strings.ToLower(s), nil
	})
	if err != nil {
		return err
	}
	params, err := normalize(p.ExcludedQueryParams, MaxExcludedQueryParams, "excluded_query_params", func(s string) (string, error) {
		s = strings.ToLower(s)
		switch {
		case len(s) > maxParamName || strings.ContainsAny(s, "&=#? \t"):
			return "", fmt.Errorf("%q is not a parameter name (no spaces or & = # ?, at most %d characters)", s, maxParamName)
		case strings.HasPrefix(s, "utm_") || strings.HasPrefix(s, "mtm_"):
			return "", fmt.Errorf("%q is a campaign parameter and is needed for attribution", s)
		}
		return s, nil
	})
	if err != nil {
		return err
	}
	hosts, err := normalize(p.AllowedHosts, MaxAllowedHosts, "allowed_hosts", func(s string) (string, error) {
		h, err := NormalizeAppID(s)
		if err != nil {
			return "", fmt.Errorf("%q is not a host name, e.g. staging.example.com", s)
		}
		return h, nil
	})
	if err != nil {
		return err
	}
	refs, err := normalize(p.ReferralExclusions, MaxReferralExclusions, "referral_exclusions", func(s string) (string, error) {
		h, err := NormalizeDomain(s)
		if err != nil {
			return "", fmt.Errorf("%q is not a host name, e.g. checkout.stripe.com", s)
		}
		return strings.TrimPrefix(h, "www."), nil
	})
	if err != nil {
		return err
	}
	if len(p.URLRules) > MaxURLRules {
		return bad("url_rules: at most %d rules", MaxURLRules)
	}
	rules := make([]URLRule, len(p.URLRules)) // a copy: the caller's slice may be shared
	for i, r := range p.URLRules {
		r.Pattern = strings.TrimSpace(r.Pattern)
		switch {
		case r.Pattern == "" || utf8.RuneCountInString(r.Pattern) > maxURLRuleText:
			return bad("url_rules: rule %d: the pattern must be 1-%d characters", i+1, maxURLRuleText)
		case utf8.RuneCountInString(r.Replacement) > maxURLRuleText:
			return bad("url_rules: rule %d: the replacement must be at most %d characters", i+1, maxURLRuleText)
		}
		if _, err := compileURLRule(r.Pattern); errors.Is(err, errURLRuleComplex) {
			return bad("url_rules: rule %d: %q is too complex (at most %d steps compiled); simplify it, e.g. fewer or smaller repeat counts", i+1, r.Pattern, maxURLRuleInsts)
		} else if err != nil {
			return bad("url_rules: rule %d: %q is not a regular expression (RE2 syntax): %v", i+1, r.Pattern, err)
		}
		rules[i] = r
	}
	p.ExcludedIPs, p.ExcludedUserAgents, p.ExcludedQueryParams, p.AllowedHosts = ips, uas, params, hosts
	p.ReferralExclusions, p.URLRules = refs, rules
	return nil
}

// maxURLRuleInsts caps the compiled program of a URL rule: its match time grows with it, and the rules run on every
// tracked URL in the collector all organizations share. Ordinary rules need well under 150.
const maxURLRuleInsts = 300

var errURLRuleComplex = errors.New("URL rule too complex")

// compileURLRule compiles a URL rule pattern, refusing one whose program exceeds maxURLRuleInsts.
func compileURLRule(pattern string) (*regexp.Regexp, error) {
	re, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return nil, err
	}
	prog, err := syntax.Compile(re.Simplify())
	if err != nil {
		return nil, err
	}
	if len(prog.Inst) > maxURLRuleInsts {
		return nil, errURLRuleComplex
	}
	return regexp.Compile(pattern)
}

// urlRuleRes caches compiled URL rule patterns.
// ponytail: never evicted; patterns are bounded by 20 per site and maxURLRuleInsts each, and change rarely; a restart
// clears replaced ones.
var urlRuleRes sync.Map // pattern → *regexp.Regexp, or nil for an invalid or too complex one (rows written before)

// RewriteURL applies the URL rules in order to the part of raw after the host (scheme://host): path, query and
// fragment; a string without a scheme is rewritten whole. A URL without a path stays as it is.
func (p Privacy) RewriteURL(raw string) string {
	if len(p.URLRules) == 0 || raw == "" {
		return raw
	}
	head, rest := "", raw
	if _, after, ok := strings.Cut(raw, "://"); ok {
		i := strings.IndexAny(after, "/?#")
		if i < 0 {
			return raw
		}
		head, rest = raw[:len(raw)-len(after)+i], after[i:]
	}
	for _, r := range p.URLRules {
		v, ok := urlRuleRes.Load(r.Pattern)
		if !ok {
			re, _ := compileURLRule(r.Pattern) // nil when invalid or too complex: the rule is skipped
			v, _ = urlRuleRes.LoadOrStore(r.Pattern, re)
		}
		if re, _ := v.(*regexp.Regexp); re != nil {
			rest = re.ReplaceAllString(rest, r.Replacement)
		}
	}
	return head + rest
}

func normalize(in []string, limit int, field string, fn func(string) (string, error)) ([]string, error) {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		v, err := fn(s)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalidPrivacy, field, err)
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	if len(out) > limit {
		return nil, fmt.Errorf("%w: %s: at most %d entries", ErrInvalidPrivacy, field, limit)
	}
	return out, nil
}

// ParseIPRange parses an IP address (a single-address range) or a CIDR range; host bits are cleared.
func ParseIPRange(s string) (netip.Prefix, error) {
	if !strings.Contains(s, "/") {
		a, err := netip.ParseAddr(s)
		if err != nil {
			return netip.Prefix{}, fmt.Errorf("%q is not an IP address or CIDR range", s)
		}
		a = a.Unmap().WithZone("")
		return netip.PrefixFrom(a, a.BitLen()), nil
	}
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%q is not an IP address or CIDR range", s)
	}
	if p.Addr().Is4In6() {
		if p.Bits() < 96 {
			return netip.Prefix{}, fmt.Errorf("%q is not an IP address or CIDR range", s)
		}
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
	}
	return p.Masked(), nil
}

// ExcludesIP reports whether ip is in one of the excluded ranges.
// ponytail: parses the (≤ 100, normally empty) list per request; precompile into the registry if it shows up in profiles.
func (p Privacy) ExcludesIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, s := range p.ExcludedIPs {
		if pfx, err := ParseIPRange(s); err == nil && pfx.Contains(ip) {
			return true
		}
	}
	return false
}

// ExcludesUserAgent reports whether ua contains one of the excluded substrings (case-insensitive).
func (p Privacy) ExcludesUserAgent(ua string) bool {
	if len(p.ExcludedUserAgents) == 0 {
		return false
	}
	ua = strings.ToLower(ua)
	for _, s := range p.ExcludedUserAgents {
		if strings.Contains(ua, strings.ToLower(s)) {
			return true
		}
	}
	return false
}

// StripsParam reports whether the query parameter name (decoded) is removed: a default or a site-listed name,
// compared case-insensitively, or a name that looks like a credential (secretParam).
func (p Privacy) StripsParam(name string) bool {
	name = strings.ToLower(name)
	return slices.Contains(DefaultExcludedQueryParams, name) || slices.Contains(p.ExcludedQueryParams, name) ||
		secretParam(name)
}

// secretWords mark a parameter name (lowercased) as a credential wherever they appear in it: access_token,
// client_secret, x-amz-signature, jwt, PHPSESSID, oauth_verifier, new_password …
var secretWords = []string{"token", "secret", "password", "passwd", "jwt", "signature", "auth", "session", "sessid"}

// secretParam reports whether the lowercased name looks like a credential: it contains one of secretWords or ends
// in _key. Campaign parameters (utm_*, mtm_*) never are, and neither is "author" (WordPress ?author=).
func secretParam(name string) bool {
	if strings.HasPrefix(name, "utm_") || strings.HasPrefix(name, "mtm_") || name == "author" {
		return false
	}
	return strings.HasSuffix(name, "_key") || slices.ContainsFunc(secretWords, func(w string) bool { return strings.Contains(name, w) })
}

// RetentionCutoff returns the instant before which a site's events are deleted at now: midnight in the site's zone
// loc (nil = UTC) of the local date RetentionMonths months back, or the zero time when data is kept forever. The day
// is capped at the end of that month (Mar 31 minus 1 month is Feb 28, not Mar 3), so the cutoff never runs ahead of
// the configured period and never moves backwards from one day to the next.
func (p Privacy) RetentionCutoff(now time.Time, loc *time.Location) time.Time {
	if p.RetentionMonths <= 0 {
		return time.Time{}
	}
	if loc == nil {
		loc = time.UTC
	}
	y, m, d := now.In(loc).Date()
	first := time.Date(y, m-time.Month(p.RetentionMonths), 1, 0, 0, 0, 0, loc)
	return time.Date(first.Year(), first.Month(), min(d, first.AddDate(0, 1, -1).Day()), 0, 0, 0, 0, loc).UTC()
}

// AllowsHost reports whether a page on host (as in a URL, any case) may send events for a site with domain: the
// domain, an allowed host, or a subdomain of either. Loopback hosts (localhost, 127.0.0.1, ::1) count as one
// another, so they pass only for a loopback site domain or when listed. An empty domain allows every host.
func (p Privacy) AllowsHost(domain, host string) bool {
	if domain == "" {
		return true
	}
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if isLoopback(host) {
		host = "localhost"
	}
	for _, d := range append([]string{domain}, p.AllowedHosts...) {
		if isLoopback(d) {
			d = "localhost"
		}
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

func isLoopback(h string) bool {
	if a, err := netip.ParseAddr(h); err == nil {
		return a.IsLoopback()
	}
	return h == "localhost" || strings.HasSuffix(h, ".localhost")
}

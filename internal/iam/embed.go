package iam

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
)

// Embed tokens (MCP concept §5, §6.6, use case 1b): an owner or admin defines an embed profile (sites, a trusted filter
// dimension, tools, data classes, lifetime, per-subject quota); the app's backend mints one short-lived token per chat
// session with a service token holding embed:mint, choosing only the subject; the app's LLM calls /mcp/embed with it.
// The token is signed, not stored: on every use EmbedAuth checks the profile (still enabled) and the minting token
// (not revoked, still holding embed:mint), so disabling either stops every token at once.

// PrefixEmbed starts every embed token; EmbedAudience is the only endpoint that accepts them.
const (
	PrefixEmbed   = "adke_"
	EmbedAudience = "/mcp/embed"
)

// EmbedTools are the MCP tools an embed profile may allow: exactly the registry's EmbedOK tools, which all run through
// semantic.Engine.Run and so apply the row filter (mcpserver checks both).
var EmbedTools = []string{"query", "get_timeseries", "get_anomalies", "render_chart"}

// EmbedClasses are the data classes an embed profile may allow: aggregate always, commerce optionally; visitor and
// error_text never.
var EmbedClasses = []string{"aggregate", "commerce"}

// Embed profile bounds.
const (
	EmbedDefaultTTL   = 15 // minutes
	EmbedMaxTTL       = 60
	EmbedDefaultQuota = 20 // calls per minute and subject
	EmbedMaxQuota     = 600
	maxEmbedSites     = 100
)

// TrustedDimensionPrefix starts the custom properties only a backend can set: the collector drops props.srv_* from
// every event that is not sent with an ingest token (POST /api/v1/ingest/events with a service token holding
// ingest:write), so a visitor can never claim another subject's value. An embed profile filters on one of them.
const TrustedDimensionPrefix = "srv_"

var (
	trustedDimRe = regexp.MustCompile(`^(props|visit_props)\.srv_[A-Za-z0-9_.-]{1,60}$`)
	subjectRe    = regexp.MustCompile(`^[A-Za-z0-9._:@-]{1,128}$`)
)

// TrustedDimension reports whether dim is a dimension only backends can set: props.srv_<key> or visit_props.srv_<key>.
func TrustedDimension(dim string) bool { return trustedDimRe.MatchString(dim) }

// ValidSubject reports whether s can be an embed token's subject: 1-128 letters, digits and . _ : @ -.
func ValidSubject(s string) bool { return subjectRe.MatchString(s) }

// EmbedProfile is what an embed token may do (embed_profiles).
type EmbedProfile struct {
	ID              int64     `json:"id"`
	OrgID           uint32    `json:"org_id"`
	Name            string    `json:"name" doc:"Shown in AI access and the audit log."`
	SiteIDs         []uint32  `json:"site_ids" nullable:"false" doc:"The websites and apps its tokens may read (1-100)."`
	FilterDimension string    `json:"filter_dimension" doc:"The trusted dimension every query is filtered on, equal to the token's subject: props.srv_<key> or visit_props.srv_<key> (custom properties only a backend can send)."`
	Tools           []string  `json:"tools" nullable:"false" doc:"Allowed MCP tools: query, get_timeseries, get_anomalies, render_chart."`
	Classes         []string  `json:"classes" nullable:"false" doc:"Allowed data classes: aggregate (always) and commerce."`
	TTLMinutes      int       `json:"ttl_minutes" doc:"Lifetime of its tokens in minutes, 1-60."`
	QuotaPerMin     int       `json:"quota_per_min" doc:"Tool calls per minute per subject, 1-600."`
	Enabled         bool      `json:"enabled" doc:"Off: no token is minted and every token of the profile is refused at once."`
	CreatedBy       int64     `json:"created_by,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	// LastUsedAt is the last call with one of its tokens, recorded at most once a minute (EmbedAuth.Used); nil = never.
	LastUsedAt *time.Time `json:"last_used_at" doc:"Last call with one of its tokens (to the minute); null = never."`
	// Trashed are the sites of SiteIDs that are in the trash or gone (filled by the store): tokens skip them.
	Trashed []uint32 `json:"-"`
}

// LiveSiteIDs are the profile's sites that are not in the trash.
func (p EmbedProfile) LiveSiteIDs() []uint32 {
	return slices.DeleteFunc(slices.Clone(p.SiteIDs), func(id uint32) bool { return slices.Contains(p.Trashed, id) })
}

// Validate checks p's fields, fills the defaults (all tools, aggregate, 15 minutes, 20 calls per minute) and sorts
// its lists. Sites are checked against the org by the caller.
func (p *EmbedProfile) Validate() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidInput, fmt.Sprintf(format, a...))
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || len([]rune(p.Name)) > 100 {
		return bad("name must be 1-100 characters")
	}
	slices.Sort(p.SiteIDs)
	if p.SiteIDs = slices.Compact(p.SiteIDs); len(p.SiteIDs) == 0 || len(p.SiteIDs) > maxEmbedSites || p.SiteIDs[0] == 0 {
		return bad("site_ids must list 1-%d websites or apps", maxEmbedSites)
	}
	if !TrustedDimension(p.FilterDimension) {
		return bad("filter_dimension must be a trusted dimension: props.%s<key> or visit_props.%s<key>, which only "+
			"events sent with an ingest token can carry", TrustedDimensionPrefix, TrustedDimensionPrefix)
	}
	if len(p.Tools) == 0 {
		p.Tools = slices.Clone(EmbedTools)
	}
	for _, t := range p.Tools {
		if !slices.Contains(EmbedTools, t) {
			return bad("tool %q is not available to embed tokens (one of %v)", t, EmbedTools)
		}
	}
	if !slices.Contains(p.Classes, "aggregate") {
		p.Classes = append(p.Classes, "aggregate")
	}
	for _, c := range p.Classes {
		if !slices.Contains(EmbedClasses, c) {
			return bad("data class %q is never available to embed tokens (one of %v)", c, EmbedClasses)
		}
	}
	p.TTLMinutes = cmpOr(p.TTLMinutes, EmbedDefaultTTL)
	if p.TTLMinutes < 1 || p.TTLMinutes > EmbedMaxTTL {
		return bad("ttl_minutes must be 1-%d", EmbedMaxTTL)
	}
	p.QuotaPerMin = cmpOr(p.QuotaPerMin, EmbedDefaultQuota)
	if p.QuotaPerMin < 1 || p.QuotaPerMin > EmbedMaxQuota {
		return bad("quota_per_min must be 1-%d", EmbedMaxQuota)
	}
	for _, l := range []*[]string{&p.Tools, &p.Classes} {
		slices.Sort(*l)
		*l = slices.Compact(*l)
	}
	return nil
}

func cmpOr(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}

// EmbedClaims are the signed contents of an embed token. Everything but Sub comes from the profile at minting time;
// EmbedAuth narrows them to the profile as it is now on every use.
type EmbedClaims struct {
	V       int      `json:"v"`
	Aud     string   `json:"aud"`
	Org     uint32   `json:"org"`
	Profile int64    `json:"pid"`
	Sites   []uint32 `json:"sites"`
	Dim     string   `json:"dim"`
	Sub     string   `json:"sub"`
	Tools   []string `json:"tools"`
	Classes []string `json:"classes"`
	Iat     int64    `json:"iat"`
	Exp     int64    `json:"exp"`
	Act     int64    `json:"act"` // the minting service token (api_tokens.id)
}

// MintEmbed signs a token for subject under profile p, minted by service token act. The caller has checked that act
// holds embed:mint on p's sites and that p is enabled.
func MintEmbed(key []byte, p EmbedProfile, act int64, subject string, now time.Time) (string, EmbedClaims, error) {
	if !ValidSubject(subject) {
		return "", EmbedClaims{}, fmt.Errorf("%w: subject must be 1-128 letters, digits and . _ : @ -", ErrInvalidInput)
	}
	if len(key) == 0 {
		return "", EmbedClaims{}, ErrDisabled
	}
	c := EmbedClaims{V: 1, Aud: EmbedAudience, Org: p.OrgID, Profile: p.ID, Sites: p.SiteIDs, Dim: p.FilterDimension, Sub: subject,
		Tools: p.Tools, Classes: p.Classes, Iat: now.Unix(), Exp: now.Add(time.Duration(p.TTLMinutes) * time.Minute).Unix(), Act: act}
	b, err := json.Marshal(c)
	if err != nil {
		return "", c, err
	}
	payload := PrefixEmbed + base64.RawURLEncoding.EncodeToString(b)
	return payload + "." + base64.RawURLEncoding.EncodeToString(embedMAC(key, payload)), c, nil
}

func embedMAC(key []byte, payload string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(payload))
	return m.Sum(nil)
}

// ParseEmbed verifies an embed token's signature, audience and lifetime (at most EmbedMaxTTL, whatever it claims); any
// failure is ErrUnauthenticated.
func ParseEmbed(key []byte, token string, now time.Time) (EmbedClaims, error) {
	var c EmbedClaims
	payload, sig, ok := strings.Cut(token, ".")
	if len(key) == 0 || !ok || len(token) > 4096 || !strings.HasPrefix(payload, PrefixEmbed) {
		return c, ErrUnauthenticated
	}
	mac, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(mac, embedMAC(key, payload)) {
		return c, ErrUnauthenticated
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload[len(PrefixEmbed):])
	if err != nil || json.Unmarshal(raw, &c) != nil {
		return c, ErrUnauthenticated
	}
	if c.V != 1 || c.Aud != EmbedAudience || c.Org == 0 || !now.Before(time.Unix(c.Exp, 0)) || time.Unix(c.Iat, 0).After(now.Add(time.Minute)) ||
		c.Exp-c.Iat > EmbedMaxTTL*60 {
		return c, ErrUnauthenticated
	}
	return c, nil
}

// EmbedProfileStore reads embed profiles (internal/storage/postgres); ErrNotFound for unknown ids and other orgs.
type EmbedProfileStore interface {
	EmbedProfile(ctx context.Context, orgID uint32, id int64) (EmbedProfile, error)
}

// TokenResolver resolves a stored token to its current principal (*Service.TokenPrincipal).
type TokenResolver interface {
	TokenPrincipal(ctx context.Context, orgID uint32, id int64) (authz.Principal, error)
}

// EmbedAuth verifies embed tokens: the signature (Key, derived from ADNEK_SECRET_KEY), the profile as it is now and
// the minting token as it is now.
type EmbedAuth struct {
	Key []byte
	// PreviousKey (from ADNEK_SECRET_KEY_PREVIOUS) still verifies the tokens it signed before PreviousIssuedBefore, so
	// the chat sessions open while ADNEK_SECRET_KEY is rotated keep working. PreviousIssuedBefore is the rotation: when
	// the current key was first seen (stored per key fingerprint, so a restart does not move it), or
	// ADNEK_SECRET_KEY_PREVIOUS_UNTIL. Tokens live at most EmbedMaxTTL (ParseEmbed), so a leaked old key signs nothing
	// that works later than an hour after the rotation.
	PreviousKey          []byte
	PreviousIssuedBefore time.Time
	Profiles             EmbedProfileStore
	Tokens               TokenResolver
	// Used records a profile's last use (embed_profiles.last_used_at); called at most once a minute per profile and
	// process, errors only logged. nil: not recorded.
	Used func(ctx context.Context, orgID uint32, profileID int64) error
	Now  func() time.Time // nil: time.Now

	mu   sync.Mutex
	used map[int64]time.Time // profile -> last Used call
}

// ErrEmbedNoSites refuses a token whose profile has no website or app left outside the trash.
var ErrEmbedNoSites = fmt.Errorf("%w: every website and app of this embed profile is in the trash", ErrUnauthenticated)

// EmbedSession is a verified embed token: the principal its calls run as, and its claims narrowed to the profile.
type EmbedSession struct {
	Principal authz.Principal
	Claims    EmbedClaims
	Quota     int // the profile's calls per minute and subject
}

// Verify resolves an embed token. The principal is the minting service token's (its role and grants, so a narrower
// role narrows the token too) with the credential replaced: type embed, scope stats:read, the sites of the token and
// profile on which the minter still holds embed:mint, data classes other than the allowed ones denied, the row filter
// dimension = subject, over MCP (the org's MCP policy applies). Every failure is ErrUnauthenticated except store errors.
// ponytail: no cache, so revocation is immediate at the price of the profile and token lookups on every MCP request;
// cache them for a few seconds if embed traffic shows in Postgres load (revocation then takes that long).
func (e *EmbedAuth) Verify(ctx context.Context, token string) (EmbedSession, error) {
	now := time.Now()
	if e.Now != nil {
		now = e.Now()
	}
	c, err := ParseEmbed(e.Key, token, now)
	if err != nil && len(e.PreviousKey) > 0 {
		if c, err = ParseEmbed(e.PreviousKey, token, now); err == nil && !time.Unix(c.Iat, 0).Before(e.PreviousIssuedBefore) {
			err = ErrUnauthenticated
		}
	}
	if err != nil {
		return EmbedSession{}, err
	}
	ctx = authz.WithTenant(ctx, c.Org) // the signature vouches for the org
	prof, err := e.Profiles.EmbedProfile(ctx, c.Org, c.Profile)
	if errors.Is(err, ErrNotFound) {
		return EmbedSession{}, ErrUnauthenticated
	}
	if err != nil {
		return EmbedSession{}, err
	}
	if !prof.Enabled || prof.FilterDimension != c.Dim {
		return EmbedSession{}, ErrUnauthenticated
	}
	minter, err := e.Tokens.TokenPrincipal(ctx, c.Org, c.Act)
	if err != nil {
		return EmbedSession{}, err // revoked, expired or orphaned: ErrUnauthenticated
	}
	if minter.Cred.Type != authz.CredServiceToken || minter.AgentAccount != nil || minter.OrgID != c.Org {
		return EmbedSession{}, ErrUnauthenticated
	}
	var sites []uint32
	trashed := false
	for _, id := range c.Sites {
		switch {
		case !slices.Contains(prof.SiteIDs, id) || !authz.Decide(minter, authz.EmbedMint, authz.Site(c.Org, id, false)).Allowed():
		case slices.Contains(prof.Trashed, id):
			trashed = true
		default:
			sites = append(sites, id)
		}
	}
	switch {
	case len(sites) == 0 && trashed:
		return EmbedSession{}, ErrEmbedNoSites
	case len(sites) == 0:
		return EmbedSession{}, ErrUnauthenticated
	}
	c.Sites = sites
	c.Tools = slices.DeleteFunc(slices.Clone(c.Tools), func(t string) bool { return !slices.Contains(prof.Tools, t) })
	c.Classes = slices.DeleteFunc(slices.Clone(c.Classes), func(cl string) bool { return !slices.Contains(prof.Classes, cl) })
	// The minter's own MCP restrictions narrow its tokens too (concept §3.2: restrictions only narrow).
	mr := minter.Cred.Restrictions
	deny := slices.Concat([]string{"error_text", "visitor"}, mr.DenyClasses)
	if !slices.Contains(c.Classes, "commerce") {
		deny = append(deny, "commerce")
	}
	slices.Sort(deny)
	p := minter
	p.Via, p.AuthMethod, p.Agent = authz.ViaMCP, "embed", nil
	// The minter's read_bytes_per_day: counted under the minting token (credential ID c.Act), so every session it minted
	// and the token's own calls share one budget. Its call limits stay its own; the profile's quota counts per subject.
	p.Cred = authz.Credential{Type: authz.CredEmbed, ID: c.Act, Scopes: []authz.Permission{authz.StatsRead}, SiteIDs: sites,
		Restrictions: authz.Restrictions{DenyClasses: slices.Compact(deny), WriteMode: authz.WriteRead, Toolsets: mr.Toolsets,
			MaxRangeDays: mr.MaxRangeDays, RowFilter: &authz.RowFilter{Dimension: c.Dim, Value: c.Sub},
			Limits: authz.Limits{ReadBytesPerDay: mr.Limits.ReadBytesPerDay}}}
	e.markUsed(ctx, c.Org, c.Profile, now)
	return EmbedSession{Principal: p, Claims: c, Quota: prof.QuotaPerMin}, nil
}

// markUsed calls e.Used for profile id at most once a minute (per process; the store keeps its own minute too).
func (e *EmbedAuth) markUsed(ctx context.Context, orgID uint32, id int64, now time.Time) {
	if e.Used == nil {
		return
	}
	e.mu.Lock()
	last, seen := e.used[id]
	if seen && now.Sub(last) < time.Minute {
		e.mu.Unlock()
		return
	}
	if e.used == nil {
		e.used = map[int64]time.Time{}
	}
	e.used[id] = now
	e.mu.Unlock()
	if err := e.Used(ctx, orgID, id); err != nil {
		slog.WarnContext(ctx, "embed profile: record last use", "profile", id, "err", err)
	}
}

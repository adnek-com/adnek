package notify

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/i18n"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mail"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Service holds the dependencies of the API side (CRUD helpers, previews, test sends) and the Job.
type Service struct {
	Store  Store
	Events EventStore // nil: event webhooks are off
	// WebhookMaxPerHour caps error_group webhook deliveries like EventHook.MaxPerHour (0: no cap).
	WebhookMaxPerHour int
	Sites             SiteSource
	Groups            GroupSource // nil: groups are queried as plain sites (and have no numbers)
	Users             UserSource
	Goals             GoalSource // nil: goal metrics are named "Goal <id>"
	Orgs              NameSource // nil: messages carry no org name
	Runner            Runner
	// Activity gives each site's first and latest event (tracking_stopped; unusual skips history before the first
	// event). nil: tracking_stopped alerts fail to evaluate and unusual alerts use the full history.
	Activity sites.ActivityFunc
	// ErrorGroups lists a site's error groups with their states (behind the query limit; errors.go). nil:
	// new_error_group alerts fail to evaluate and error_group webhooks are not sent.
	ErrorGroups semantic.ErrorGroupsFunc
	Catalog     *semantic.Catalog
	Mail        mail.Sender  // nil or mail.Noop: email deliveries fail with "SMTP is not configured"
	HTTP        *http.Client // the SSRF-guarded client (egress.NewClient with egress.PublicIP)
	Sealer      Sealer       // nil: channels cannot be created or used (ADNEK_SECRET_KEY unset)
	BaseURL     string
	Log         *slog.Logger
	Now         func() time.Time

	lastErrorScan time.Time              // the job's last error_group webhook scan (errors.go)
	errorDropped  map[EventKey]time.Time // error_group deliveries the hourly cap dropped, when (errors.go)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Service) orgName(ctx context.Context, orgID uint32, lang string) (string, error) {
	if s.Orgs == nil {
		return i18n.T(lang, "your organization"), nil
	}
	n, err := s.Orgs.OrgName(ctx, orgID)
	if err != nil {
		return i18n.T(lang, "your organization"), err
	}
	return n, nil
}

// ChannelsAvailable reports whether channels can be stored (a secret key is configured).
func (s *Service) ChannelsAvailable() bool { return s.Sealer != nil }

// NewChannel validates and seals a new channel; lang is the language of its messages (en or de). secret is the
// webhook signing secret, returned once ("" for Slack and Teams).
func (s *Service) NewChannel(ctx context.Context, orgID uint32, name, kind, rawURL, lang string, by int64) (Channel, string, error) {
	if s.Sealer == nil {
		return Channel{}, "", ErrUnavailable
	}
	if !slices.Contains([]string{KindSlack, KindTeams, KindWebhook}, kind) {
		return Channel{}, "", invalid("kind must be slack, teams or webhook")
	}
	c := Channel{OrgID: orgID, Name: strings.TrimSpace(name), Kind: kind, CreatedBy: by, Language: i18n.Lang(lang)}
	if c.Name == "" {
		return Channel{}, "", invalid("enter a name")
	}
	if err := s.setURL(&c, rawURL); err != nil {
		return Channel{}, "", err
	}
	var secret string
	if kind == KindWebhook {
		var err error
		if secret, err = s.rotate(&c); err != nil {
			return Channel{}, "", err
		}
	}
	c, err := s.Store.CreateChannel(ctx, c)
	return c, secret, err
}

// ChannelPatch changes a channel; nil fields stay.
type ChannelPatch struct {
	Name         *string
	URL          *string
	Language     *string
	RotateSecret bool
}

// UpdateChannel applies p to channel id of org; secret is set when it was rotated.
func (s *Service) UpdateChannel(ctx context.Context, orgID uint32, id int64, p ChannelPatch) (Channel, string, error) {
	if s.Sealer == nil {
		return Channel{}, "", ErrUnavailable
	}
	c, err := s.Store.GetChannel(ctx, orgID, id)
	if err != nil {
		return Channel{}, "", err
	}
	if p.Name != nil {
		if c.Name = strings.TrimSpace(*p.Name); c.Name == "" {
			return Channel{}, "", invalid("enter a name")
		}
	}
	if p.Language != nil {
		c.Language = i18n.Lang(*p.Language)
	}
	if p.URL != nil {
		if err := s.setURL(&c, *p.URL); err != nil {
			return Channel{}, "", err
		}
		c.VerifiedAt = nil // another destination: a person verifies it again
	}
	var secret string
	if p.RotateSecret {
		if c.Kind != KindWebhook {
			return Channel{}, "", invalid("only webhooks have a signing secret")
		}
		if secret, err = s.rotate(&c); err != nil {
			return Channel{}, "", err
		}
	}
	c, err = s.Store.UpdateChannel(ctx, c)
	return c, secret, err
}

func (s *Service) setURL(c *Channel, raw string) error {
	host, err := ValidateChannelURL(raw)
	if err != nil {
		return err
	}
	sealed, err := s.Sealer.Seal([]byte(strings.TrimSpace(raw)), iam.SealedIn(urlColumn, int64(c.OrgID)))
	if err != nil {
		return err
	}
	c.Host, c.URLSealed = host, sealed
	return nil
}

func (s *Service) rotate(c *Channel) (string, error) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	secret := "whsec_" + base64.RawURLEncoding.EncodeToString(b)
	sealed, err := s.Sealer.Seal([]byte(secret), iam.SealedIn(secretColumn, int64(c.OrgID)))
	if err != nil {
		return "", err
	}
	c.SecretSealed = sealed
	return secret, nil
}

// recipient resolves a member to an email address when they may receive data of siteIDs: an active user with a
// verified address who holds stats:read on every site (their role and grants as of now). lang is the language of
// their emails: their account language (users.locale), else English.
func (s *Service) recipient(ctx context.Context, orgID uint32, userID int64, siteIDs []uint32) (addr, lang string, err error) {
	u, err := s.Users.UserByID(ctx, userID)
	if err != nil {
		return "", i18n.EN, errors.New("the member no longer exists")
	}
	lang = i18n.Lang(u.Locale)
	if u.Status != "active" || u.EmailVerifiedAt == nil || !validEmail(u.Email) {
		return u.Email, lang, errors.New("the member's account is disabled or the email address is not verified")
	}
	g, pols, err := s.Users.UserGrants(ctx, userID)
	if err != nil {
		return u.Email, lang, err
	}
	p := authz.Principal{Kind: authz.KindUser, UserID: userID, AAL: 2, Grants: g, Policies: pols}
	list, err := s.Sites.SitesByIDs(ctx, siteIDs)
	if err == nil {
		list, err = s.expand(ctx, list...) // a group's numbers are its members': stats:read on each
	}
	if err != nil {
		return u.Email, lang, err
	}
	for _, site := range list {
		if site.OrgID == orgID && !authz.Decide(p, authz.StatsRead, authz.Site(site.OrgID, site.ID, site.VisitorLogEnabled)).Allowed() {
			return u.Email, lang, errors.New("the member can no longer read " + site.Name)
		}
	}
	return u.Email, lang, nil
}

// alertDeliveries builds the outbox rows of an alert notice: one email per member, one post per channel, each in
// the recipient's language (notice renders the notice in one). Members without access and deleted channels get a
// failed row, so the log explains the gap.
func (s *Service) alertDeliveries(ctx context.Context, a Alert, site sites.Site, event string, notice func(lang string) notice, now time.Time) ([]Delivery, error) {
	var ds []Delivery
	base := Delivery{OrgID: a.OrgID, AlertID: &a.ID, Event: event, Status: StatusPending, NextAttemptAt: &now}
	payloads := map[string][]byte{} // per language
	for _, uid := range a.Channels.MemberIDs {
		d := base
		d.Kind = KindEmail
		addr, lang, err := s.recipient(ctx, a.OrgID, uid, []uint32{site.ID})
		d.Target = addr
		if d.Target == "" {
			d.Target = fmt.Sprintf("user %d", uid)
		}
		if err != nil {
			d.Status, d.Error, d.NextAttemptAt = StatusFailed, err.Error(), nil
		} else {
			if payloads[lang] == nil {
				m, err := notice(lang).email()
				if err != nil {
					return nil, err
				}
				payloads[lang], _ = json.Marshal(m)
			}
			d.Payload = payloads[lang]
		}
		ds = append(ds, d)
	}
	for _, cid := range a.Channels.ChannelIDs {
		d := base
		d.ChannelID = &cid
		c, err := s.Store.GetChannel(ctx, a.OrgID, cid)
		if err != nil {
			d.Kind, d.Target, d.ChannelID = KindWebhook, fmt.Sprintf("channel %d", cid), nil
			d.Status, d.Error, d.NextAttemptAt = StatusFailed, "the channel was deleted", nil
			ds = append(ds, d)
			continue
		}
		d.Kind, d.Target = c.Kind, c.Name
		n := notice(c.Language)
		switch c.Kind {
		case KindSlack:
			d.Payload = n.slack()
		case KindTeams:
			d.Payload = n.teams()
		default:
			d.Payload = n.webhook(now)
		}
		ds = append(ds, d)
	}
	return ds, nil
}

// TestAlert sends a "test" notice of a with the latest complete period to its targets now and logs the
// deliveries. Each target gets one attempt; the returned rows say what happened.
func (s *Service) TestAlert(ctx context.Context, a Alert, site sites.Site) ([]Delivery, error) {
	loc, err := siteLocation(site)
	if err != nil {
		return nil, err
	}
	now := s.now()
	cur := lastComplete(a.Period, now, loc)
	var value float64
	var v verdict
	if a.Condition == TrackingStopped {
		var x *float64
		if v, x, err = s.checkStopped(ctx, a.AlertRule, site, now); err != nil {
			return nil, err
		}
		cur = Window{now, now}
		if x != nil {
			value = *x
		}
	} else if a.Condition == NewErrorGroup {
		if value, v, err = s.newGroups(ctx, site, cur); err != nil {
			return nil, err
		}
	} else if value, v, err = s.check(ctx, a.AlertRule, site, cur, loc); err != nil {
		return nil, err
	}
	ds, err := s.alertDeliveries(ctx, a, site, EventTest, func(lang string) notice {
		return s.alertNotice(ctx, a, site, EventTest, cur, value, v, loc, lang)
	}, now)
	if err != nil {
		return nil, err
	}
	return s.sendNow(ctx, ds)
}

// TestChannel posts a test message to a channel now and logs it.
func (s *Service) TestChannel(ctx context.Context, c Channel) (Delivery, error) {
	now := s.now()
	loc := time.UTC
	w := lastComplete(PeriodDay, now, loc)
	site := sites.Site{OrgID: c.OrgID, Name: i18n.T(c.Language, "Example site"), Domain: "example.com"}
	a := Alert{OrgID: c.OrgID, Name: i18n.T(c.Language, "Test message"), AlertRule: AlertRule{Metric: "visits", Period: PeriodDay, Condition: Below, Threshold: 100}}
	prev := 412.0
	n := s.alertNotice(ctx, a, site, EventTest, w, 87, verdict{prev: &prev}, loc, c.Language)
	n.URL = strings.TrimRight(s.BaseURL, "/") + "/settings/channels"
	d := Delivery{OrgID: c.OrgID, ChannelID: &c.ID, Event: EventTest, Kind: c.Kind, Target: c.Name, Status: StatusPending, NextAttemptAt: &now}
	switch c.Kind {
	case KindSlack:
		d.Payload = n.slack()
	case KindTeams:
		d.Payload = n.teams()
	default:
		d.Payload = n.webhook(now)
	}
	ds, err := s.sendNow(ctx, []Delivery{d})
	if err != nil {
		return Delivery{}, err
	}
	return ds[0], nil
}

// sendNow attempts every pending delivery once, without retries, and stores the final rows as the log.
func (s *Service) sendNow(ctx context.Context, ds []Delivery) ([]Delivery, error) {
	now := s.now()
	for i := range ds {
		ds[i].CreatedAt = now
		if ds[i].Status != StatusPending {
			continue
		}
		_, err := s.deliver(ctx, ds[i])
		ds[i].Attempts, ds[i].NextAttemptAt, ds[i].Payload = 1, nil, nil
		if err != nil {
			ds[i].Status, ds[i].Error = StatusFailed, err.Error()
		} else {
			ds[i].Status, ds[i].SentAt = StatusSent, &now
		}
	}
	return ds, s.Store.InsertDeliveries(ctx, ds)
}

// reportSchedule returns the period a report sends next (the last complete one) and when it is due.
func reportSchedule(r Report, now time.Time) (Window, time.Time, *time.Location, error) {
	loc, err := location(r.Timezone)
	if err != nil {
		return Window{}, time.Time{}, nil, err
	}
	p := lastComplete(periodKind[r.Period], now, loc)
	e := p.End.In(loc)
	return p, time.Date(e.Year(), e.Month(), e.Day(), r.SendHour, 0, 0, 0, loc), loc, nil
}

// InitialPeriod is the last_period of a new report: the latest period counts as sent if its send time already
// passed, so a report created on Wednesday does not send last week's report at once.
func InitialPeriod(r Report, now time.Time) *time.Time {
	p, at, _, err := reportSchedule(r, now)
	if err != nil || now.Before(at) {
		return nil
	}
	return &p.Start
}

// renderLatest renders the report email of the latest complete period in lang (previews and test sends).
func (s *Service) renderLatest(ctx context.Context, r Report, lang string) (email, Window, error) {
	p, _, loc, err := reportSchedule(r, s.now())
	if err != nil {
		return email{}, p, err
	}
	v, err := s.renderReport(ctx, r, p, loc, lang)
	if err != nil {
		return email{}, p, err
	}
	org, _ := s.orgName(ctx, r.OrgID, lang)
	m, err := s.reportEmail(org, r, v)
	return m, p, err
}

// PreviewReport returns the HTML of the report email for the latest complete period, in lang (the viewer's).
func (s *Service) PreviewReport(ctx context.Context, r Report, lang string) (html, subject string, err error) {
	m, _, err := s.renderLatest(ctx, r, i18n.Lang(lang))
	return m.HTML, m.Subject, err
}

// TestReport sends the latest complete period of r to one member (the caller) now and logs it.
func (s *Service) TestReport(ctx context.Context, r Report, userID int64) (Delivery, error) {
	addr, lang, rerr := s.recipient(ctx, r.OrgID, userID, r.SiteIDs)
	m, _, err := s.renderLatest(ctx, r, lang)
	if err != nil {
		return Delivery{}, err
	}
	now := s.now()
	m.Subject = i18n.T(lang, "Test: %s", m.Subject)
	d := Delivery{OrgID: r.OrgID, Event: EventTest, Kind: KindEmail, Status: StatusPending, NextAttemptAt: &now}
	if r.ID != 0 {
		d.ReportID = &r.ID
	}
	err = rerr
	d.Target = addr
	if err != nil {
		d.Status, d.Error = StatusFailed, err.Error()
	} else {
		d.Payload, _ = json.Marshal(m)
	}
	ds, err := s.sendNow(ctx, []Delivery{d})
	if err != nil {
		return Delivery{}, err
	}
	return ds[0], nil
}

// sendReport renders and enqueues a due report for every recipient, then marks the period sent.
func (s *Service) sendReport(ctx context.Context, r Report, now time.Time) (bool, error) {
	p, at, loc, err := reportSchedule(r, now)
	if err != nil {
		return false, err
	}
	if now.Before(at) || (r.LastPeriod != nil && !p.Start.After(*r.LastPeriod)) {
		return false, nil
	}
	var ds []Delivery
	// One rendering per recipient language. ponytail: a mixed en/de report runs its queries twice; render the
	// numbers once and format per language if reports get many recipients in both languages.
	payloads := map[string][]byte{}
	gone := false // none of the report's sites exists any more
	render := func(lang string) ([]byte, error) {
		if b, ok := payloads[lang]; ok || gone {
			return b, nil
		}
		v, err := s.renderReport(ctx, r, p, loc, lang)
		if errors.Is(err, ErrInvalid) {
			gone = true
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		org, _ := s.orgName(ctx, r.OrgID, lang)
		m, err := s.reportEmail(org, r, v)
		if err != nil {
			return nil, err
		}
		payloads[lang], _ = json.Marshal(m)
		return payloads[lang], nil
	}
	for _, uid := range r.MemberIDs {
		d := Delivery{OrgID: r.OrgID, ReportID: &r.ID, Event: EventReport, Kind: KindEmail, Status: StatusPending, NextAttemptAt: &now}
		addr, lang, rerr := s.recipient(ctx, r.OrgID, uid, r.SiteIDs)
		d.Target = addr
		if d.Target == "" {
			d.Target = fmt.Sprintf("user %d", uid)
		}
		var payload []byte
		if rerr == nil {
			var err error
			if payload, err = render(lang); err != nil {
				return false, err
			}
		}
		switch {
		case rerr == nil && payload == nil:
			d.Status, d.Error, d.NextAttemptAt = StatusFailed, "none of the report's sites exists any more", nil
		case rerr != nil:
			d.Status, d.Error, d.NextAttemptAt = StatusFailed, rerr.Error(), nil
		default:
			d.Payload = payload
		}
		ds = append(ds, d)
	}
	return true, s.Store.RecordReport(ctx, r.OrgID, r.ID, p.Start, now, ds)
}

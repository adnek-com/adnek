package notify

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mail"
)

// Delivery retry policy: up to maxAttempts, waiting backoff[attempt-1] between them.
const maxAttempts = 5

var backoff = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour}

// errPermanent marks errors a retry cannot fix (4xx answers, refused addresses, missing configuration).
type errPermanent struct{ error }

func permanent(format string, a ...any) error { return errPermanent{fmt.Errorf(format, a...)} }

// deliver sends one delivery. retry reports whether a failure is worth another attempt.
func (s *Service) deliver(ctx context.Context, d Delivery) (retry bool, err error) {
	if d.Kind == KindEmail {
		err = s.sendEmail(ctx, d)
	} else {
		err = s.post(ctx, d)
	}
	var p errPermanent
	return err != nil && !errors.As(err, &p), err
}

func (s *Service) sendEmail(ctx context.Context, d Delivery) error {
	if !mail.Enabled(s.Mail) {
		return permanent("email is not configured on this server (ADNEK_SMTP_URL)")
	}
	var m email
	if err := json.Unmarshal(d.Payload, &m); err != nil {
		return permanent("broken payload: %w", err)
	}
	kind := "alert"
	if d.ReportID != nil {
		kind = "report"
	}
	// Report, site and goal names end up in the subject; a line break there would make the mail undeliverable.
	subject := strings.NewReplacer("\r", " ", "\n", " ").Replace(m.Subject)
	msg := mail.Message{Kind: kind, To: d.Target, Subject: subject, Body: m.Text, HTML: m.HTML}
	for _, a := range m.Attachments {
		ct := "text/csv; charset=utf-8"
		if strings.HasSuffix(a.Name, ".pdf") {
			ct = "application/pdf"
		}
		msg.Attachments = append(msg.Attachments, mail.Attachment{Name: a.Name, ContentType: ct, Data: a.Data})
	}
	err := s.Mail.Send(ctx, msg)
	if errors.Is(err, mail.ErrHeaderInjection) {
		return errPermanent{err}
	}
	return err
}

// post sends a channel delivery through the SSRF-guarded client. Webhooks are signed per attempt:
// adnek-Signature: t=<unix>,v1=hex(HMAC-SHA256(secret, "<t>.<body>")).
func (s *Service) post(ctx context.Context, d Delivery) error {
	if s.Sealer == nil {
		return permanent("channels need ADNEK_SECRET_KEY on the server")
	}
	if d.ChannelID == nil {
		return permanent("the channel was deleted")
	}
	c, err := s.Store.GetChannel(ctx, d.OrgID, *d.ChannelID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return permanent("the channel was deleted")
		}
		return err
	}
	u, err := s.Sealer.Open(c.URLSealed, iam.SealedIn(urlColumn, int64(c.OrgID)))
	if err != nil {
		return permanent("cannot decrypt the channel URL (was ADNEK_SECRET_KEY changed?)")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, string(u), bytes.NewReader(d.Payload))
	if err != nil {
		return permanent("bad channel URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "adnek-Notifications/1")
	if c.Kind == KindWebhook {
		secret, err := s.Sealer.Open(c.SecretSealed, iam.SealedIn(secretColumn, int64(c.OrgID)))
		if err != nil {
			return permanent("cannot decrypt the signing secret (was ADNEK_SECRET_KEY changed?)")
		}
		var p struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		}
		_ = json.Unmarshal(d.Payload, &p)
		ts := strconv.FormatInt(s.now().Unix(), 10)
		req.Header.Set("adnek-Signature", "t="+ts+",v1="+Sign(secret, ts, d.Payload))
		req.Header.Set("adnek-Event", p.Type)
		req.Header.Set("adnek-Delivery", p.ID)
		req.Header.Set("Idempotency-Key", p.ID) // stable per event for event webhooks (retries and redeliveries)
	}
	if s.HTTP == nil {
		return permanent("outbound HTTP is not configured")
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		if strings.Contains(err.Error(), "is not public") {
			return permanent("the address of %s is not public; adnek only posts to internet hosts", c.Host)
		}
		return fmt.Errorf("post to %s: %w", c.Host, unwrapURL(err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return permanent("%s answered %d; redirects are not followed", c.Host, resp.StatusCode)
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout:
		return fmt.Errorf("%s answered %d", c.Host, resp.StatusCode)
	}
	return permanent("%s answered %d", c.Host, resp.StatusCode)
}

// unwrapURL drops url.Error's "Post <full url>:" prefix: the URL of Slack and Teams hooks is a secret.
func unwrapURL(err error) error {
	var u interface{ Unwrap() error }
	if errors.As(err, &u) && strings.HasPrefix(err.Error(), "Post ") {
		return u.Unwrap()
	}
	return err
}

// Sign returns the hex HMAC-SHA256 of "<timestamp>.<body>" with secret (the v1 webhook signature).
func Sign(secret []byte, timestamp string, body []byte) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(timestamp + "."))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// Concurrency of the notifications job: posts per org at once, and in all. A slow endpoint (10 s timeout) holds
// at most perOrgSends slots, so other orgs keep moving within a batch. deliverBudget bounds the batch: no send
// starts after it, so one org's slow endpoint cannot hold up the next run's alerts and reports (the rest wait
// for the next run, still due).
const (
	perOrgSends = 2
	totalSends  = 16
)

var deliverBudget = 30 * time.Second

// deliverPending sends due outbox rows and records the outcome: sent, retried with backoff, or failed. Rows come
// round robin across orgs (PendingDeliveries); each org's rows are sent at most perOrgSends at a time.
func (s *Service) deliverPending(ctx context.Context, now time.Time) (sent, failed int, err error) {
	ds, err := s.Store.PendingDeliveries(ctx, now, 200)
	if err != nil {
		return 0, 0, err
	}
	start, cancel := context.WithTimeout(ctx, deliverBudget) // only gates starting; a started send runs to its end
	defer cancel()
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		total = make(chan struct{}, totalSends)
		orgs  = map[uint32]chan struct{}{}
	)
	for _, d := range ds {
		org := orgs[d.OrgID]
		if org == nil {
			org = make(chan struct{}, perOrgSends)
			orgs[d.OrgID] = org
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			org <- struct{}{} // the org's slot first: rows waiting on a slow org hold no global slot
			defer func() { <-org }()
			total <- struct{}{}
			defer func() { <-total }()
			if start.Err() != nil {
				return
			}
			var ok string
			var ferr error
			if d.Payload == nil { // loaded per send: at most totalSends payloads in memory
				if d.Payload, ferr = s.Store.DeliveryPayload(ctx, d.OrgID, d.ID); errors.Is(ferr, ErrNotFound) {
					return // deleted with its alert, report or org meanwhile
				}
			}
			if ferr == nil {
				ok, ferr = s.finishOne(ctx, d)
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case ferr != nil:
				err = cmp.Or(err, ferr)
			case ok == StatusSent:
				sent++
			case ok == StatusFailed:
				failed++
			}
		}()
	}
	wg.Wait()
	return sent, failed, err
}

// finishOne attempts d once and records the outcome; it returns d's new status.
func (s *Service) finishOne(ctx context.Context, d Delivery) (string, error) {
	retry, derr := s.deliver(ctx, d)
	d.Attempts++
	switch {
	case derr == nil:
		t := s.now()
		d.Status, d.SentAt, d.NextAttemptAt, d.Error = StatusSent, &t, nil, ""
	case retry && d.Attempts < maxAttempts:
		next := s.now().Add(backoff[min(d.Attempts, len(backoff))-1])
		d.NextAttemptAt, d.Error = &next, derr.Error()
	default:
		d.Status, d.NextAttemptAt, d.Error = StatusFailed, nil, derr.Error()
	}
	return d.Status, s.Store.FinishDelivery(ctx, d)
}

// Package mail sends adnek's transactional emails (invitations, verification, password reset, security notices).
// SMTP is optional: without it, Noop drops messages with a log line, invitation links are shown
// to the inviter, reset links come from the CLI and security notices go to the audit log only.
package mail

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"net/url"
	"strings"
	"time"
)

// Message is an email: plain text, optionally with an HTML alternative and attachments.
type Message struct {
	Kind    string // invite | verify | reset | security | alert | report (for logs; never logged with the recipient or body)
	To      string
	Subject string
	Body    string
	// HTML, if set, is sent as the multipart/alternative HTML part next to Body (notifications).
	HTML        string
	Attachments []Attachment
}

// Attachment is a file attached to a Message (e.g. CSV exports of scheduled reports).
type Attachment struct {
	Name        string // file name; must not contain quotes or line breaks
	ContentType string
	Data        []byte
}

// Sender delivers a message.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// Noop is the sender without SMTP: it delivers nothing and logs that it did not (no recipient, no link).
type Noop struct{ Log *slog.Logger }

// Send logs and drops m.
func (n Noop) Send(ctx context.Context, m Message) error {
	log := n.Log
	if log == nil {
		log = slog.Default()
	}
	log.InfoContext(ctx, "email not sent: SMTP is not configured (ADNEK_SMTP_URL)", "kind", m.Kind)
	return nil
}

// Enabled reports whether s actually delivers email (anything but Noop or nil).
func Enabled(s Sender) bool {
	switch s.(type) {
	case nil, Noop, *Noop:
		return false
	}
	return true
}

// SMTP sends through an SMTP server. smtp:// uses STARTTLS, which is required unless the host is a loopback address
// (local dev relays such as Mailpit); smtps:// uses implicit TLS.
type SMTP struct {
	addr, host     string
	implicitTLS    bool
	user, password string
	from           string
	timeout        time.Duration
}

// NewSMTP parses ADNEK_SMTP_URL (smtp://user@host:587 or smtps://user@host:465). password overrides a password
// in the URL; from is the From address (ADNEK_MAIL_FROM).
func NewSMTP(rawURL, password, from string) (*SMTP, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "smtp" && u.Scheme != "smtps") || u.Hostname() == "" {
		return nil, errors.New("mail: ADNEK_SMTP_URL must look like smtp://user@host:587 or smtps://user@host:465")
	}
	if _, err := mail.ParseAddress(from); err != nil || from == "" {
		return nil, errors.New("mail: ADNEK_MAIL_FROM must be an email address")
	}
	s := &SMTP{host: u.Hostname(), implicitTLS: u.Scheme == "smtps", from: from, timeout: 30 * time.Second}
	port := u.Port()
	if port == "" {
		port = map[bool]string{true: "465", false: "587"}[s.implicitTLS]
	}
	s.addr = net.JoinHostPort(s.host, port)
	if u.User != nil {
		s.user = u.User.Username()
		s.password, _ = u.User.Password()
	}
	if password != "" {
		s.password = password
	}
	return s, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ErrHeaderInjection is returned for a recipient, subject or attachment name with a line break (or a quote in a
// name); retrying cannot help.
var ErrHeaderInjection = errors.New("mail: header injection")

// Send delivers m.
func (s *SMTP) Send(ctx context.Context, m Message) error {
	if strings.ContainsAny(m.To+m.Subject, "\r\n") {
		return ErrHeaderInjection
	}
	for _, a := range m.Attachments {
		if strings.ContainsAny(a.Name+a.ContentType, "\"\r\n") {
			return ErrHeaderInjection
		}
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	var (
		conn net.Conn
		err  error
	)
	if s.implicitTLS {
		conn, err = (&tls.Dialer{NetDialer: &d, Config: &tls.Config{ServerName: s.host, MinVersion: tls.VersionTLS12}}).DialContext(ctx, "tcp", s.addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", s.addr)
	}
	if err != nil {
		return fmt.Errorf("mail: dial: %w", err)
	}
	_ = conn.SetDeadline(time.Now().Add(s.timeout))
	c, err := smtp.NewClient(conn, s.host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("mail: %w", err)
	}
	defer c.Close()
	if !s.implicitTLS {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(&tls.Config{ServerName: s.host, MinVersion: tls.VersionTLS12}); err != nil {
				return fmt.Errorf("mail: starttls: %w", err)
			}
		} else if !isLoopback(s.host) {
			return errors.New("mail: the SMTP server does not offer STARTTLS; use smtps:// or a server with STARTTLS")
		}
	}
	if s.user != "" {
		if err := c.Auth(smtp.PlainAuth("", s.user, s.password, s.host)); err != nil {
			return fmt.Errorf("mail: auth: %w", err)
		}
	}
	if err := c.Mail(s.from); err != nil {
		return fmt.Errorf("mail: from: %w", err)
	}
	if err := c.Rcpt(m.To); err != nil {
		return fmt.Errorf("mail: rcpt: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail: data: %w", err)
	}
	if _, err := w.Write(s.render(m)); err != nil {
		return fmt.Errorf("mail: write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: send: %w", err)
	}
	return c.Quit()
}

// render builds the RFC 5322 message with CRLF line endings.
func (s *SMTP) render(m Message) []byte {
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	var b strings.Builder
	for _, h := range [][2]string{
		{"From", s.from},
		{"To", m.To},
		{"Subject", mime.QEncoding.Encode("utf-8", m.Subject)},
		{"Date", time.Now().UTC().Format(time.RFC1123Z)},
		{"Message-ID", "<" + hex.EncodeToString(id) + "@" + s.host + ">"},
		{"MIME-Version", "1.0"},
		{"Auto-Submitted", "auto-generated"},
	} {
		b.WriteString(h[0] + ": " + h[1] + "\r\n")
	}
	if m.HTML != "" || len(m.Attachments) > 0 {
		writeMultipart(&b, m)
		return []byte(b.String())
	}
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
	// Dot-stuffing is done by net/smtp's data writer.
	b.WriteString(crlf(m.Body))
	return []byte(b.String())
}

// crlf normalizes line endings to CRLF and ends the text with one.
func crlf(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
	if !strings.HasSuffix(s, "\r\n") {
		s += "\r\n"
	}
	return s
}

// writeMultipart writes the Content-Type header and the body of a message with an HTML alternative and/or
// attachments: multipart/mixed (with attachments) around multipart/alternative (text, then HTML). Text parts
// are quoted-printable (HTML lines can exceed SMTP's 998-octet limit), attachments base64 in 76-column lines.
func writeMultipart(b *strings.Builder, m Message) {
	alt := func(w *multipart.Writer) {
		for _, p := range [][2]string{{"text/plain", m.Body}, {"text/html", m.HTML}} {
			if p[1] == "" {
				continue
			}
			pw, _ := w.CreatePart(textproto.MIMEHeader{
				"Content-Type": {p[0] + "; charset=utf-8"}, "Content-Transfer-Encoding": {"quoted-printable"},
			})
			qw := quotedprintable.NewWriter(pw)
			_, _ = qw.Write([]byte(crlf(p[1])))
			_ = qw.Close()
		}
	}
	top := multipart.NewWriter(b)
	if len(m.Attachments) == 0 {
		b.WriteString("Content-Type: multipart/alternative; boundary=" + top.Boundary() + "\r\n\r\n")
		alt(top)
		_ = top.Close()
		return
	}
	b.WriteString("Content-Type: multipart/mixed; boundary=" + top.Boundary() + "\r\n\r\n")
	var inner strings.Builder
	aw := multipart.NewWriter(&inner)
	alt(aw)
	_ = aw.Close()
	pw, _ := top.CreatePart(textproto.MIMEHeader{"Content-Type": {"multipart/alternative; boundary=" + aw.Boundary()}})
	_, _ = pw.Write([]byte(inner.String()))
	for _, a := range m.Attachments {
		ct := a.ContentType
		if ct == "" {
			ct = "application/octet-stream"
		}
		pw, _ := top.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {ct},
			"Content-Disposition":       {mime.FormatMediaType("attachment", map[string]string{"filename": a.Name})},
			"Content-Transfer-Encoding": {"base64"},
		})
		enc := base64.StdEncoding.EncodeToString(a.Data)
		for len(enc) > 76 {
			_, _ = pw.Write([]byte(enc[:76] + "\r\n"))
			enc = enc[76:]
		}
		_, _ = pw.Write([]byte(enc + "\r\n"))
	}
	_ = top.Close()
}

// Account emails are in the recipient's UI language (users.locale): "de" German, anything else English.
// Alert and report emails (internal/notify) use the catalog in internal/i18n.

func german(lang string) bool { return strings.HasPrefix(lang, "de") }

const (
	footer   = "\n\n-- \nadnek Analytics. You get this email because of activity on your account; you cannot reply to it.\n"
	footerDE = "\n\n-- \nadnek Analytics. Diese E-Mail wurde wegen einer Aktivität im adnek-Konto versendet; Antworten ist nicht möglich.\n"
)

// Invite is the invitation email (§5.4: only an emailed invitation verifies the address), in the inviter's language.
func Invite(to, org, inviter, role, link string, expires time.Time, lang string) Message {
	if german(lang) {
		who := "Einladung"
		if inviter != "" {
			who = inviter + " lädt ein"
		}
		return Message{Kind: "invite", To: to, Subject: "Einladung zu " + org + " auf adnek", Body: fmt.Sprintf(
			"%s: %s auf adnek beitreten, Rolle %s.\n\nEinladung annehmen:\n%s\n\nDer Link ist gültig bis %s. Wurde diese Einladung nicht erwartet, diese E-Mail einfach ignorieren.%s",
			who, org, role, link, expires.UTC().Format("2.1.2006 15:04 MST"), footerDE)}
	}
	who := "You have"
	if inviter != "" {
		who = inviter + " has"
	}
	return Message{Kind: "invite", To: to, Subject: "Invitation to " + org + " on adnek", Body: fmt.Sprintf(
		"%s invited you to join %s on adnek as %s.\n\nAccept the invitation:\n%s\n\nThe link is valid until %s. If you did not expect this invitation, ignore this email.%s",
		who, org, role, link, expires.UTC().Format("2 Jan 2006 15:04 MST"), footer)}
}

// VerifyEmail asks the user to confirm their address (link valid 24 h).
func VerifyEmail(to, link, lang string) Message {
	if german(lang) {
		return Message{Kind: "verify", To: to, Subject: "E-Mail-Adresse bestätigen", Body: fmt.Sprintf(
			"Bestätigung, dass diese Adresse zum adnek-Konto gehört:\n%s\n\nDer Link ist 24 Stunden gültig. Ohne eigene Anfrage diese E-Mail einfach ignorieren.%s",
			link, footerDE)}
	}
	return Message{Kind: "verify", To: to, Subject: "Confirm your email address", Body: fmt.Sprintf(
		"Confirm that this address belongs to your adnek account:\n%s\n\nThe link is valid for 24 hours. If you did not ask for this, ignore this email.%s",
		link, footer)}
}

// PasswordReset carries a reset link (valid 30 min, single use).
func PasswordReset(to, link, lang string) Message {
	if german(lang) {
		return Message{Kind: "reset", To: to, Subject: "adnek-Passwort zurücksetzen", Body: fmt.Sprintf(
			"Für das adnek-Konto wurde ein neues Passwort angefordert. Hier lässt es sich festlegen:\n%s\n\n"+
				"Der Link ist 30 Minuten gültig und funktioniert einmal. Das Zurücksetzen meldet überall ab; Passkey oder "+
				"Authenticator-App werden bei der Anmeldung weiterhin abgefragt. Ohne eigene Anfrage diese E-Mail ignorieren; das Passwort bleibt unverändert.%s",
			link, footerDE)}
	}
	return Message{Kind: "reset", To: to, Subject: "Reset your adnek password", Body: fmt.Sprintf(
		"Someone asked to reset the password of your adnek account. Set a new password here:\n%s\n\n"+
			"The link is valid for 30 minutes and works once. Resetting signs you out everywhere; if you use a passkey or an "+
			"authenticator app you still need it to sign in. If you did not ask for this, ignore this email; your password stays unchanged.%s",
		link, footer)}
}

// Notice is the text of a security notice in English and German.
type Notice struct{ EN, DE string }

// SecurityNotice tells the user about a security-relevant change on their account.
func SecurityNotice(to string, what Notice, lang string) Message {
	if german(lang) {
		return Message{Kind: "security", To: to, Subject: "Sicherheitshinweis zum adnek-Konto", Body: fmt.Sprintf(
			"%s\n\nWar das eine eigene Änderung, ist nichts zu tun. Andernfalls das Passwort zurücksetzen und Sitzungen, Passkeys und Tokens "+
				"unter Konto prüfen oder einen Administrator kontaktieren.%s", what.DE, footerDE)}
	}
	return Message{Kind: "security", To: to, Subject: "Security notice for your adnek account", Body: fmt.Sprintf(
		"%s\n\nIf this was you, nothing to do. If not, reset your password and review your sessions, passkeys and tokens "+
			"under Account, or contact an administrator.%s", what.EN, footer)}
}

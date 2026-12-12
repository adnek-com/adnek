package mail

import (
	"context"
	"log/slog"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// fakeSMTP is a minimal SMTP server (no TLS) that records one message.
type fakeSMTP struct {
	addr string
	got  chan string
}

func startFake(t *testing.T, auth bool) *fakeSMTP {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	f := &fakeSMTP{addr: l.Addr().String(), got: make(chan string, 1)}
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		tp := textproto.NewConn(c)
		_ = tp.PrintfLine("220 fake ESMTP")
		var rcpt, data string
		for {
			line, err := tp.ReadLine()
			if err != nil {
				return
			}
			switch cmd := strings.ToUpper(strings.Fields(line + " x")[0]); cmd {
			case "EHLO":
				if auth {
					_ = tp.PrintfLine("250-fake\r\n250 AUTH PLAIN")
				} else {
					_ = tp.PrintfLine("250 fake")
				}
			case "AUTH":
				_ = tp.PrintfLine("235 ok")
			case "MAIL":
				_ = tp.PrintfLine("250 ok")
			case "RCPT":
				rcpt = line
				_ = tp.PrintfLine("250 ok")
			case "DATA":
				_ = tp.PrintfLine("354 go")
				lines, err := tp.ReadDotLines()
				if err != nil {
					return
				}
				data = strings.Join(lines, "\n")
				_ = tp.PrintfLine("250 queued")
			case "QUIT":
				_ = tp.PrintfLine("221 bye")
				f.got <- rcpt + "\n" + data
				return
			default:
				_ = tp.PrintfLine("502 unknown")
			}
		}
	}()
	return f
}

func TestSMTPSend(t *testing.T) {
	for _, auth := range []bool{false, true} {
		f := startFake(t, auth)
		user := ""
		if auth {
			user = "bot@"
		}
		s, err := NewSMTP("smtp://"+user+f.addr, "secret", "adnek@example.com")
		if err != nil {
			t.Fatal(err)
		}
		m := Invite("jane@example.com", "Acme", "Joe", "analyst", "https://a.example/invite/x", time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC), "")
		m.Body += "\n.leading dot line"
		if err := s.Send(context.Background(), m); err != nil {
			t.Fatalf("auth=%v: %v", auth, err)
		}
		got := <-f.got
		for _, want := range []string{"RCPT TO:<jane@example.com>", "From: adnek@example.com", "Subject: Invitation to Acme on adnek",
			"Joe has invited you to join Acme on adnek as analyst.", "https://a.example/invite/x", "\n.leading dot line"} {
			if !strings.Contains(got, want) {
				t.Errorf("auth=%v: message lacks %q:\n%s", auth, want, got)
			}
		}
	}
}

func TestSMTPRejects(t *testing.T) {
	for _, u := range []string{"http://x", "smtp://", ":bad"} {
		if _, err := NewSMTP(u, "", "a@example.com"); err == nil {
			t.Errorf("NewSMTP(%q) accepted", u)
		}
	}
	if _, err := NewSMTP("smtp://h", "", "not an address"); err == nil {
		t.Error("bad from accepted")
	}
	s, _ := NewSMTP("smtps://u:p@mail.example.com", "", "a@example.com")
	if s.addr != "mail.example.com:465" || !s.implicitTLS || s.password != "p" {
		t.Errorf("smtps parse = %+v", s)
	}
	if err := s.Send(context.Background(), Message{To: "a@example.com\r\nBcc: x@example.com"}); err == nil {
		t.Error("header injection accepted")
	}
	// A non-loopback server without STARTTLS is refused: nothing listens here, so dialing fails first;
	// the loopback exemption itself is covered by TestSMTPSend.
	if !isLoopback("127.0.0.1") || !isLoopback("localhost") || isLoopback("mail.example.com") {
		t.Error("isLoopback")
	}
}

func TestTemplatesAndNoop(t *testing.T) {
	for _, m := range []Message{
		VerifyEmail("a@example.com", "https://x/verify", ""),
		PasswordReset("a@example.com", "https://x/reset", "en"),
		SecurityNotice("a@example.com", Notice{EN: "Your password was changed."}, ""),
		VerifyEmail("a@example.com", "https://x/verify", "de"),
		PasswordReset("a@example.com", "https://x/reset", "de"),
		SecurityNotice("a@example.com", Notice{DE: "Das Passwort wurde geändert."}, "de"),
		Invite("a@example.com", "Acme", "Ann", "analyst", "https://x/invite", time.Now(), "de"),
	} {
		if m.Kind == "" || m.Subject == "" || !strings.Contains(m.Body, "adnek") {
			t.Errorf("template %+v", m)
		}
	}
	if de := VerifyEmail("a@example.com", "https://x/verify", "de"); !strings.Contains(de.Subject, "bestätigen") {
		t.Errorf("German template subject = %q", de.Subject)
	}
	if Enabled(Noop{}) || Enabled(nil) || !Enabled(&SMTP{}) {
		t.Error("Enabled")
	}
	var b strings.Builder
	n := Noop{Log: slog.New(slog.NewTextHandler(&b, nil))}
	if err := n.Send(context.Background(), PasswordReset("a@example.com", "https://x/reset?token=secret", "")); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "secret") || strings.Contains(b.String(), "a@example.com") || !strings.Contains(b.String(), "kind=reset") {
		t.Errorf("noop log = %q (must name the kind, never the link or recipient)", b.String())
	}
}

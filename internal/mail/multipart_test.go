package mail

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
)

// TestRenderMultipart parses a rendered notification back: mixed(alternative(text, html), csv).
func TestRenderMultipart(t *testing.T) {
	s := &SMTP{from: "adnek@example.com", host: "smtp.example.com"}
	long := strings.Repeat("<td>x</td>", 200) // a single HTML line > 998 octets must survive (quoted-printable)
	raw := s.render(Message{To: "a@example.com", Subject: "Weekly report", Body: "Visits 12",
		HTML: "<p>Visits 12</p>" + long, Attachments: []Attachment{{Name: "shop-pages.csv", ContentType: "text/csv", Data: []byte("page,visits\n/,12\n")}}})
	for line := range strings.SplitSeq(string(raw), "\r\n") {
		if len(line) > 998 {
			t.Fatalf("line of %d octets", len(line))
		}
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	mt, params, _ := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if mt != "multipart/mixed" {
		t.Fatalf("content type %s", mt)
	}
	r := multipart.NewReader(msg.Body, params["boundary"])
	alt, err := r.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	_, ap, _ := mime.ParseMediaType(alt.Header.Get("Content-Type"))
	ar := multipart.NewReader(alt, ap["boundary"])
	var bodies []string
	for {
		p, err := ar.NextPart() // decodes quoted-printable
		if err != nil {
			break
		}
		b, _ := io.ReadAll(p)
		bodies = append(bodies, p.Header.Get("Content-Type")+"|"+string(b))
	}
	if len(bodies) != 2 || !strings.HasPrefix(bodies[0], "text/plain") || !strings.Contains(bodies[1], long) {
		t.Fatalf("alternative parts = %q", bodies)
	}
	att, err := r.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	if att.FileName() != "shop-pages.csv" {
		t.Errorf("attachment name %q", att.FileName())
	}
	b, _ := io.ReadAll(att)
	if !strings.Contains(string(b), "cGFnZS") { // base64 of "page,..."
		t.Errorf("attachment body %q", b)
	}
	// Plain messages are unchanged.
	if plain := string(s.render(Message{To: "a@example.com", Subject: "x", Body: "hi"})); !strings.Contains(plain, "Content-Type: text/plain; charset=utf-8\r\n") {
		t.Errorf("plain message:\n%s", plain)
	}
}

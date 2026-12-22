package egress

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestPublicIP(t *testing.T) {
	for addr, want := range map[string]bool{
		"93.184.216.34": true, "2606:2800:220:1:248:1893:25c8:1946": true,
		"127.0.0.1": false, "10.1.2.3": false, "169.254.169.254": false, "100.64.0.1": false, "::1": false,
		"fe80::1": false, "fd00::1": false, "::ffff:127.0.0.1": false, "64:ff9b::a00:1": false, "2002:a00:1::": false,
		"::127.0.0.1": false, "::a9fe:a9fe": false, "fec0::1": false, "2001:0:4136:e378::1": false, "240.0.0.1": false,
	} {
		if got := PublicIP(netip.MustParseAddr(addr)); got != want {
			t.Errorf("PublicIP(%s) = %v, want %v", addr, got, want)
		}
	}
}

// TestClient: the guard refuses loopback after resolution (also via "localhost") and never follows redirects.
func TestClient(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "https://169.254.169.254/", http.StatusFound)
		}
	}))
	defer ts.Close()
	tlsCfg := ts.Client().Transport.(*http.Transport).TLSClientConfig
	guarded := NewClient(time.Second, PublicIP, tlsCfg)
	for _, u := range []string{ts.URL, strings.Replace(ts.URL, "127.0.0.1", "localhost", 1)} {
		if _, err := guarded.Get(u); err == nil || !strings.Contains(err.Error(), "not public") {
			t.Errorf("GET %s: %v", u, err)
		}
	}
	open := NewClient(time.Second, func(netip.Addr) bool { return true }, tlsCfg)
	resp, err := open.Get(ts.URL + "/redirect")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Errorf("redirect followed: %d", resp.StatusCode)
	}
}

func TestInternalIP(t *testing.T) {
	for addr, want := range map[string]bool{
		"93.184.216.34": true, "10.1.2.3": true, "192.168.1.10": true, "172.16.0.1": true, "fd12::1": true,
		"127.0.0.1": false, "::1": false, "169.254.169.254": false, "fe80::1": false, "fd00:ec2::254": false,
		"100.100.100.200": false, "0.0.0.0": false, "::ffff:127.0.0.1": false, "168.63.129.16": false,
	} {
		if got := InternalIP(netip.MustParseAddr(addr)); got != want {
			t.Errorf("InternalIP(%s) = %v, want %v", addr, got, want)
		}
	}
}

// Every response body is capped: reading past MaxBody fails instead of buffering an endless answer.
func TestClientBodyLimit(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := MaxBody
		if r.URL.Path == "/big" {
			n++
		}
		_, _ = w.Write(make([]byte, n))
	}))
	defer ts.Close()
	c := NewClient(5*time.Second, func(netip.Addr) bool { return true }, ts.Client().Transport.(*http.Transport).TLSClientConfig)
	for path, wantErr := range map[string]bool{"/fits": false, "/big": true} {
		resp, err := c.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if gotErr := errors.Is(err, ErrBodyTooLarge); gotErr != wantErr || !wantErr && len(b) != MaxBody {
			t.Errorf("%s: read %d bytes, err %v", path, len(b), err)
		}
	}
}

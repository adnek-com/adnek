package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLoadRoles(t *testing.T) {
	for _, tc := range []struct {
		env     string
		want    []string
		has     string
		wantErr bool
	}{
		{env: "api, web", want: []string{"api", "web"}, has: RoleWeb},
		{env: " collector , worker ,", want: []string{"collector", "worker"}, has: RoleWorker},
		{env: "all", want: []string{"all"}, has: RoleMCP},
		{env: "api,nope", wantErr: true},
		{env: " , ", wantErr: true},
	} {
		t.Run(tc.env, func(t *testing.T) {
			t.Setenv("ADNEK_ROLES", tc.env)
			c, err := Load()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("want error, got roles %q", c.Roles)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(c.Roles, tc.want) {
				t.Fatalf("roles = %q, want %q", c.Roles, tc.want)
			}
			if !c.HasRole(tc.has) {
				t.Fatalf("HasRole(%q) = false", tc.has)
			}
		})
	}
}

func TestIAMConfig(t *testing.T) {
	t.Setenv("ADNEK_BASE_URL", "https://analytics.example.com:8443")
	key := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(key, []byte("AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADNEK_SECRET_KEY_FILE", key)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if k, err := c.Key(); err != nil || len(k) != 32 || k[31] != 31 {
		t.Fatalf("Key() = %v, %v", k, err)
	}
	t.Setenv("ADNEK_SECRET_KEY_PREVIOUS_UNTIL", "2026-12-15T10:00:00Z")
	if c, err := Load(); err != nil || !c.SecretKeyPreviousUntil.Equal(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("ADNEK_SECRET_KEY_PREVIOUS_UNTIL: %v %v", c.SecretKeyPreviousUntil, err)
	}
	t.Setenv("ADNEK_SECRET_KEY_PREVIOUS_UNTIL", "")
	// Coolify always generates an admin password; without an email it is ignored, not an error.
	t.Setenv("ADNEK_ADMIN_PASSWORD", "generated-but-unused")
	if c, err := Load(); err != nil || c.AdminEmail != "" {
		t.Errorf("ADNEK_ADMIN_PASSWORD without ADNEK_ADMIN_EMAIL: %v", err)
	}
	t.Setenv("ADNEK_ADMIN_PASSWORD", "")
	if rp, origins := c.Passkey(); rp != "analytics.example.com" || !slices.Equal(origins, []string{"https://analytics.example.com:8443"}) {
		t.Errorf("Passkey() = %q %q", rp, origins)
	}
	for name, env := range map[string][2]string{
		"short key":        {"ADNEK_SECRET_KEY", "c2hvcnQ="},
		"admin no pw":      {"ADNEK_ADMIN_EMAIL", "a@example.com"},
		"smtp no from":     {"ADNEK_SMTP_URL", "smtp://localhost:25"},
		"relative base":    {"ADNEK_BASE_URL", "/x"},
		"rotation no time": {"ADNEK_SECRET_KEY_PREVIOUS_UNTIL", "tomorrow"},
		"rotation no pin":  {"ADNEK_SECRET_KEY_PREVIOUS", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}, // INJ-2: pseudonyms would change
		"site no domain":   {"ADNEK_BOOTSTRAP_SITE_TRACKING_HOST", "t.example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(env[0], env[1])
			if _, err := Load(); err == nil {
				t.Errorf("%s=%s accepted", env[0], env[1])
			}
		})
	}
}

func TestHostConfig(t *testing.T) {
	t.Setenv("ADNEK_BASE_URL", "https://Analytics.Example.com:8443/")
	t.Setenv("ADNEK_ADMIN_HOSTS", " localhost , analytics.example.com,adnek.internal. ")
	t.Setenv("ADNEK_STRICT_HOSTS", "true")
	t.Setenv("ADNEK_PUBLIC_IPS", "203.0.113.7,2001:db8::7")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := c.AdminHostnames(); !slices.Equal(got, []string{"analytics.example.com", "localhost", "adnek.internal"}) {
		t.Errorf("AdminHostnames = %q", got)
	}
	if !c.StrictHosts || len(c.PublicIPs) != 2 || c.PublicIPs[1].String() != "2001:db8::7" {
		t.Errorf("StrictHosts %v PublicIPs %v", c.StrictHosts, c.PublicIPs)
	}
	id := c.InstanceID()
	c.BaseURL = "https://Analytics.Example.com:8443"
	if len(id) != 16 || c.InstanceID() != id {
		t.Errorf("InstanceID %q must be stable per base URL (trailing slash ignored)", id)
	}
	if c.BaseURL = "https://other.example"; c.InstanceID() == id {
		t.Error("InstanceID must differ per base URL")
	}
	t.Setenv("ADNEK_PUBLIC_IPS", "not-an-ip")
	if _, err := Load(); err == nil {
		t.Error("invalid ADNEK_PUBLIC_IPS accepted")
	}
}

func TestMain(m *testing.M) {
	// The database URLs have no defaults; the other tests are about everything else.
	_ = os.Setenv("ADNEK_POSTGRES_URL", "postgres://u:p@db:5432/adnek")
	_ = os.Setenv("ADNEK_CLICKHOUSE_URL", "clickhouse://u:p@ch:9000/adnek")
	os.Exit(m.Run())
}

// No built-in credentials: the roles that use a database refuse to start without its URL.
func TestDatabaseURLsRequired(t *testing.T) {
	for _, tc := range []struct {
		roles, unset string
		ok           bool
	}{
		{"all", "ADNEK_POSTGRES_URL", false},
		{"all", "ADNEK_CLICKHOUSE_URL", false},
		{"collector,worker", "ADNEK_CLICKHOUSE_URL", false},
		{"collector", "ADNEK_CLICKHOUSE_URL", true},
		{"web", "ADNEK_POSTGRES_URL", true},
	} {
		t.Run(tc.roles+" without "+tc.unset, func(t *testing.T) {
			t.Setenv("ADNEK_NATS_URL", "nats://nats:4222") // split roles need it
			t.Setenv("ADNEK_ROLES", tc.roles)
			t.Setenv(tc.unset, "")
			if _, err := Load(); (err == nil) != tc.ok {
				t.Errorf("Load() error %v, want ok=%v", err, tc.ok)
			}
		})
	}
	if c, err := Load(); err != nil || c.MetricsAddr != "127.0.0.1:9090" {
		t.Errorf("metrics address %q (%v), want loopback by default", c.MetricsAddr, err)
	}
}

// The compose files preset ADNEK_GEOIP_URL; an empty ADNEK_GEOIP_PATH still turns geo (and the download) off.
func TestGeoIPURLWithoutPath(t *testing.T) {
	t.Setenv("ADNEK_GEOIP_URL", "https://download.example/{month}.mmdb.gz")
	t.Setenv("ADNEK_GEOIP_PATH", "")
	if c, err := Load(); err != nil || c.GeoIPURL != "" {
		t.Errorf("GeoIPURL %q (%v), want empty without a path", c.GeoIPURL, err)
	}
	t.Setenv("ADNEK_GEOIP_PATH", "/data/geo.mmdb")
	if c, err := Load(); err != nil || c.GeoIPURL == "" {
		t.Errorf("GeoIPURL %q (%v), want kept with a path", c.GeoIPURL, err)
	}
}

// Zero or negative timeouts and limits that would break the service are refused at start (ARCH-12).
func TestValidateTimeoutsAndLimits(t *testing.T) {
	for _, kv := range [][2]string{
		{"ADNEK_QUERY_TIMEOUT", "0s"}, {"ADNEK_SHUTDOWN_TIMEOUT", "0s"}, {"ADNEK_NATS_REPLICAS", "0"},
		{"ADNEK_NATS_REPLICAS", "7"}, {"ADNEK_COLLECTOR_RATE", "-1"}, {"ADNEK_QUERY_CONCURRENCY_TOTAL", "-1"},
	} {
		t.Run(kv[0]+"="+kv[1], func(t *testing.T) {
			t.Setenv(kv[0], kv[1])
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), "must") {
				t.Errorf("Load() = %v, want a validation error", err)
			}
		})
	}
	t.Setenv("ADNEK_COLLECTOR_RATE", "0") // 0 disables a limit
	if _, err := Load(); err != nil {
		t.Error(err)
	}
}

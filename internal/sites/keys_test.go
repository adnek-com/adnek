package sites

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"
)

func TestNormalizeKey(t *testing.T) {
	name := "  Website  "
	got, err := NormalizeKey(&name, []string{"https://WWW.Example.com/", " http://localhost:5173 ", "https://www.example.com", ""})
	if err != nil || name != "Website" || !slices.Equal(got, []string{"https://www.example.com", "http://localhost:5173"}) {
		t.Fatalf("got %q %v %v", name, got, err)
	}
	for _, bad := range []string{"www.example.com", "https://x.example/path", "ftp://x.example", "https://u@x.example", "https://x.example?q=1"} {
		n := "k"
		if _, err := NormalizeKey(&n, []string{bad}); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	empty := " "
	if _, err := NormalizeKey(&empty, nil); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("empty name: %v", err)
	}
	many := make([]string, MaxAllowedOrigins+1)
	for i := range many {
		many[i] = "https://a" + string(rune('a'+i)) + ".example"
	}
	n := "k"
	if _, err := NormalizeKey(&n, many); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("too many origins: %v", err)
	}
}

func TestKeyAllowsOrigin(t *testing.T) {
	open := Key{}
	limited := Key{AllowedOrigins: []string{"https://www.example.com"}}
	switch {
	case !open.AllowsOrigin("https://evil.example"):
		t.Error("a key without allowed origins takes any origin")
	case !limited.AllowsOrigin(""):
		t.Error("requests without Origin (apps, servers) pass")
	case !limited.AllowsOrigin("https://WWW.example.com"):
		t.Error("origins compare case-insensitively")
	case limited.AllowsOrigin("https://evil.example"), limited.AllowsOrigin("null"):
		t.Error("an unlisted origin passed")
	}
}

func TestRegistryCredentials(t *testing.T) {
	calls, fail := 0, false
	var seen []Usage
	reg := NewRegistry(func(context.Context) ([]Site, error) {
		return []Site{{ID: 1, OrgID: 9}}, nil
	}, time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil))).UseCredentials(
		func(_ context.Context, list []Site, used Usage) (Credentials, error) {
			calls++
			seen = append(seen, used)
			if fail {
				return Credentials{}, errors.New("db down")
			}
			if len(list) != 1 {
				t.Errorf("sites %v", list)
			}
			return Credentials{Keys: map[string]Key{"kh": {ID: 3, SiteID: 1}},
				Tokens: map[string]IngestToken{"th": {ID: 4, OrgID: 9, Sites: []uint32{1}}}}, nil
		})
	ctx := context.Background()
	if err := reg.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if k, ok := reg.Key(ctx, "kh"); !ok || k.ID != 3 {
		t.Errorf("key %v %v", k, ok)
	}
	if tk, ok := reg.IngestToken(ctx, "th"); !ok || !tk.Covers(1) || tk.Covers(2) {
		t.Errorf("token %v %v", tk, ok)
	}
	// A miss reloads (rate-limited), so a key created a moment ago works at once.
	if _, ok := reg.Key(ctx, "nope"); ok || calls != 2 {
		t.Errorf("miss: calls %d", calls)
	}
	reg.MarkUsed(3, false)
	reg.MarkUsed(3, false)
	reg.MarkUsed(4, true)
	fail = true
	if err := reg.Refresh(ctx); err == nil {
		t.Fatal("refresh error swallowed")
	}
	if _, ok := reg.Key(ctx, "kh"); !ok {
		t.Error("a failed refresh dropped the credentials")
	}
	fail = false
	if err := reg.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	// The usage of the failed refresh is offered again, once per id.
	last := seen[len(seen)-1]
	if !slices.Equal(last.Keys, []int64{3}) || !slices.Equal(last.Tokens, []int64{4}) {
		t.Errorf("usage %+v", seen)
	}
	if err := reg.Refresh(ctx); err != nil || len(seen[len(seen)-1].Keys) != 0 {
		t.Errorf("usage kept after a successful refresh: %+v", seen)
	}
}

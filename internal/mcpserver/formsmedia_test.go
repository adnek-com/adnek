package mcpserver

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/semantic"
)

// get_forms and get_media run with the site's time zone, mark and clean visitor-supplied names, and refuse foreign sites.
func TestGetFormsAndMedia(t *testing.T) {
	s := fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "Europe/Berlin"}}, 2: {{ID: 2, OrgID: 2}}}
	var gotForms semantic.FormsQuery
	forms := func(_ context.Context, _, _ uint32, q semantic.FormsQuery) (*semantic.FormsReport, error) {
		gotForms = q
		return &semantic.FormsReport{Forms: []semantic.FormRow{{Form: "sign\u202eup", Views: 3}},
			Fields: []semantic.FormField{{Field: "email", Reached: 2}}}, nil
	}
	media := func(_ context.Context, _, _ uint32, _ semantic.MediaQuery) (*semantic.MediaReport, error) {
		return &semantic.MediaReport{Media: []semantic.MediaRow{{Media: "https://vimeo.com/1", Plays: 4}}}, nil
	}
	srv := httptest.NewServer(Handler(Options{Sites: s, Engine: &fakeEngine{}, Auth: testAuth, Version: "test", Forms: forms, Media: media}))
	defer srv.Close()
	cs := connect(t, srv.URL, "org1")
	res, text := call(t, cs, "get_forms", map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-31", "form": "signup"})
	if res.IsError || gotForms.Timezone != "Europe/Berlin" || gotForms.Form != "signup" || !strings.Contains(text, `"form":"signup"`) ||
		!strings.Contains(text, `"field":"email"`) || res.Meta["io.adnek/untrusted_columns"] == nil {
		t.Errorf("get_forms: %v %s %+v", res.IsError, text, gotForms)
	}
	if res, text := call(t, cs, "get_media", map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-31"}); res.IsError ||
		!strings.Contains(text, `"plays":4`) {
		t.Errorf("get_media: %v %s", res.IsError, text)
	}
	if res, text := call(t, cs, "get_media", map[string]any{"site_id": 2, "from": "2026-03-01", "to": "2026-03-31"}); !res.IsError {
		t.Errorf("foreign site: %s", text)
	}
}

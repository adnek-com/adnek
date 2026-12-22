package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
)

func TestGetFormsAndMedia(t *testing.T) {
	var fail error
	var gotForm semantic.FormsQuery
	var gotSite uint32
	forms := func(_ context.Context, _, siteID uint32, q semantic.FormsQuery) (*semantic.FormsReport, error) {
		gotForm, gotSite = q, siteID
		if fail != nil {
			return nil, fail
		}
		return &semantic.FormsReport{Forms: []semantic.FormRow{{Form: "signup", Views: 3}},
			Fields: []semantic.FormField{{Field: "email", Reached: 2}}}, nil
	}
	var gotMedia semantic.MediaQuery
	media := func(_ context.Context, _, _ uint32, q semantic.MediaQuery) (*semantic.MediaReport, error) {
		gotMedia = q
		if fail != nil {
			return nil, fail
		}
		return &semantic.MediaReport{Media: []semantic.MediaRow{{Media: "https://vimeo.com/1", Plays: 4}}}, nil
	}
	o := Options{Forms: forms, Media: media}
	resp := newTestAPIWith(t, o).Get("/api/v1/sites/3/forms?from=2026-03-01&to=2026-03-31&form=signup", bearer("org1"))
	if body := resp.Body.String(); resp.Code != http.StatusOK || !strings.Contains(body, `"form":"signup"`) || !strings.Contains(body, `"field":"email"`) {
		t.Fatalf("forms: %d %s", resp.Code, body)
	}
	if gotSite != 3 || gotForm.Form != "signup" || gotForm.Timezone != "Europe/Berlin" {
		t.Errorf("forms query = %+v (site %d), want the form and the site's timezone", gotForm, gotSite)
	}
	resp = newTestAPIWith(t, o).Get("/api/v1/sites/3/media?from=2026-03-01&to=2026-03-31", bearer("org1"))
	if body := resp.Body.String(); resp.Code != http.StatusOK || !strings.Contains(body, `"plays":4`) || gotMedia.Timezone != "Europe/Berlin" {
		t.Fatalf("media: %d %s", resp.Code, body)
	}

	for name, tc := range map[string]struct {
		o    Options
		url  string
		tok  string
		err  error
		want int
	}{
		"foreign site":  {o, "/api/v1/sites/2/forms?from=2026-03-01&to=2026-03-31", "org1", nil, http.StatusNotFound},
		"missing scope": {o, "/api/v1/sites/1/media?from=2026-03-01&to=2026-03-31", "ingest", nil, http.StatusForbidden},
		"no token":      {o, "/api/v1/sites/1/forms?from=2026-03-01&to=2026-03-31", "", nil, http.StatusUnauthorized},
		"no range":      {o, "/api/v1/sites/1/media", "org1", nil, http.StatusBadRequest},
		"invalid":       {o, "/api/v1/sites/1/forms?from=2026-03-01&to=2026-03-31", "org1", fmt.Errorf("%w: bad", semantic.ErrInvalidQuery), http.StatusUnprocessableEntity},
		"busy":          {o, "/api/v1/sites/1/media?from=2026-03-01&to=2026-03-31", "org1", querylimit.ErrBusy, http.StatusTooManyRequests},
		"failure":       {o, "/api/v1/sites/1/forms?from=2026-03-01&to=2026-03-31", "org1", fmt.Errorf("clickhouse down"), http.StatusInternalServerError},
		"unavailable":   {Options{}, "/api/v1/sites/1/media?from=2026-03-01&to=2026-03-31", "org1", nil, http.StatusServiceUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			fail = tc.err
			var args []any
			if tc.tok != "" {
				args = append(args, bearer(tc.tok))
			}
			resp := newTestAPIWith(t, tc.o).Get(tc.url, args...)
			if resp.Code != tc.want {
				t.Errorf("status = %d, want %d: %s", resp.Code, tc.want, resp.Body)
			}
			if strings.Contains(resp.Body.String(), "clickhouse down") {
				t.Error("internal error leaked")
			}
		})
	}
}

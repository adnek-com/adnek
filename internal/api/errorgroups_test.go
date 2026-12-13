package api

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestListErrorGroups(t *testing.T) {
	var got semantic.ErrorGroupQuery
	var gotSite uint32
	var fail error
	fn := func(_ context.Context, _, siteID uint32, q semantic.ErrorGroupQuery) ([]semantic.ErrorGroup, error) {
		got, gotSite = q, siteID
		if fail != nil {
			return nil, fail
		}
		return []semantic.ErrorGroup{{Fingerprint: "0123456789abcdef", Type: "TypeError", Source: "browser", Events: 3, State: "regressed"}}, nil
	}
	api := newTestAPIWith(t, Options{ErrorGroups: fn})
	resp := api.Get("/api/v1/sites/3/error-groups?from=2026-12-01&to=2026-12-07&source=server&state=all&release=r1&env=production&limit=5&filter=country%3D%3DDE%3Bpage%3D%3D%252Fcheckout", bearer("org1"))
	body := resp.Body.String()
	if resp.Code != http.StatusOK || !strings.HasPrefix(body, `[{"fingerprint":"0123456789abcdef"`) || !strings.Contains(body, `"state":"regressed"`) {
		t.Fatalf("status = %d: %s", resp.Code, body)
	}
	berlin, _ := time.LoadLocation("Europe/Berlin") // site 3's time zone: the days are its days
	if gotSite != 3 || !got.From.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, berlin)) || !got.To.Equal(time.Date(2026, 12, 8, 0, 0, 0, 0, berlin)) ||
		got.Source != "server" || got.State != "all" || got.Release != "r1" || got.Env != "production" || got.Limit != 5 ||
		!reflect.DeepEqual(got.Filters, []semantic.Filter{{Dimension: "country", Op: "eq", Values: []string{"DE"}}, {Dimension: "page", Op: "eq", Values: []string{"/checkout"}}}) || got.VisitorLevel {
		t.Errorf("query = %+v", got)
	}
	if resp := api.Get("/api/v1/sites/1/error-groups", bearer("org1")); resp.Code != http.StatusOK || got.To.Sub(got.From) != 30*24*time.Hour {
		t.Errorf("default period: %d %v – %v", resp.Code, got.From, got.To)
	}
	for name, tc := range map[string]struct {
		path string
		tok  string
		err  error
		want int
	}{
		"foreign site":  {"/api/v1/sites/2/error-groups", "org1", nil, http.StatusNotFound},
		"missing scope": {"/api/v1/sites/1/error-groups", "ingest", nil, http.StatusForbidden},
		"bad source":    {"/api/v1/sites/1/error-groups?source=cli", "org1", nil, http.StatusUnprocessableEntity},
		"bad date":      {"/api/v1/sites/1/error-groups?from=1.12.2026", "org1", nil, http.StatusUnprocessableEntity},
		"bad filter":    {"/api/v1/sites/1/error-groups?filter=nope%3D%3Dx", "org1", nil, http.StatusUnprocessableEntity},
		"no segment":    {"/api/v1/sites/1/error-groups?segment_id=9", "org1", nil, http.StatusNotFound},
		"bad state":     {"/api/v1/sites/1/error-groups?state=x", "org1", fmt.Errorf("%w: state must be …", semantic.ErrInvalidQuery), http.StatusUnprocessableEntity},
		"busy":          {"/api/v1/sites/1/error-groups", "org1", querylimit.ErrBusy, http.StatusTooManyRequests},
		"failure":       {"/api/v1/sites/1/error-groups", "org1", fmt.Errorf("clickhouse down"), http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			fail = tc.err
			resp := api.Get(tc.path, bearer(tc.tok))
			if resp.Code != tc.want || strings.Contains(resp.Body.String(), "clickhouse down") {
				t.Errorf("status = %d, want %d: %s", resp.Code, tc.want, resp.Body)
			}
		})
	}
	if resp := newTestAPIWith(t, Options{}).Get("/api/v1/sites/1/error-groups", bearer("org1")); resp.Code != http.StatusServiceUnavailable {
		t.Errorf("unavailable: %d", resp.Code)
	}
}

type fakeErrorStates struct{ got []sites.ErrorGroupState }

func (f *fakeErrorStates) SetErrorGroupState(_ context.Context, s sites.ErrorGroupState) (sites.ErrorGroupState, error) {
	f.got = append(f.got, s)
	s.UpdatedAt = time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	return s, nil
}

func TestSetErrorGroupState(t *testing.T) {
	exc := func(_ context.Context, _, _ uint32, fp string) (*semantic.ExceptionGroup, error) {
		if fp != "0123456789abcdef" {
			return nil, semantic.ErrExceptionNotFound
		}
		return &semantic.ExceptionGroup{Fingerprint: fp, Events: 41}, nil
	}
	store := &fakeErrorStates{}
	log := &auditLog{}
	api := newTestAPIWith(t, Options{Exception: exc, ErrorStates: store, Audit: &audit.Writer{Store: log}})
	const path = "/api/v1/sites/1/error-groups/%s/state"
	resp := api.Put(fmt.Sprintf(path, "0123456789abcdef"), bearer("writer"), map[string]any{"state": "ignored", "ignore_count": 10, "note": " JIRA-7 "})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"state":"ignored"`) || !strings.Contains(resp.Body.String(), `"ignore_count":10`) {
		t.Fatalf("status = %d: %s", resp.Code, resp.Body)
	}
	if s := store.got[0]; s.OrgID != 1 || s.SiteID != 1 || s.IgnoreBase != 41 || s.Note != "JIRA-7" || s.Fingerprint != "0123456789abcdef" {
		t.Errorf("stored %+v", s)
	}
	if got := log.actions(); len(got) != 1 || got[0] != "error_group.state_set:error_group" ||
		log.evs[0].TargetID != "0123456789abcdef" || log.evs[0].SiteID != 1 || log.evs[0].Details["state"] != "ignored" {
		t.Errorf("audit = %v %+v", got, log.evs)
	}
	log.evs = nil
	for name, tc := range map[string]struct {
		fp, tok string
		body    map[string]any
		want    int
	}{
		"resolved in a release": {"0123456789abcdef", "writer", map[string]any{"state": "resolved", "resolved_in_release": "2.0"}, http.StatusOK},
		"stats:read only":       {"0123456789abcdef", "org1", map[string]any{"state": "open"}, http.StatusForbidden},
		"unknown group":         {"fedcba9876543210", "writer", map[string]any{"state": "open"}, http.StatusNotFound},
		"regressed is derived":  {"0123456789abcdef", "writer", map[string]any{"state": "regressed"}, http.StatusUnprocessableEntity},
		"release of an open":    {"0123456789abcdef", "writer", map[string]any{"state": "open", "resolved_in_release": "2.0"}, http.StatusUnprocessableEntity},
	} {
		t.Run(name, func(t *testing.T) {
			if resp := api.Put(fmt.Sprintf(path, tc.fp), bearer(tc.tok), tc.body); resp.Code != tc.want {
				t.Errorf("status = %d, want %d: %s", resp.Code, tc.want, resp.Body)
			}
		})
	}
	if len(store.got) != 2 {
		t.Errorf("%d stores, want 2", len(store.got))
	}
	if resp := api.Put(fmt.Sprintf("/api/v1/sites/2/error-groups/%s/state", "0123456789abcdef"), bearer("writer"), map[string]any{"state": "open"}); resp.Code != http.StatusNotFound {
		t.Errorf("foreign site: %d", resp.Code)
	}
}

// The period is bounded like the other reports (the engine checks it before any query): 422.
func TestListErrorGroupsRange(t *testing.T) {
	eng := semantic.NewEngine(nil, semantic.DefaultCatalog(), time.Second) // never queried
	api := newTestAPIWith(t, Options{ErrorGroups: eng.ErrorGroups})
	resp := api.Get("/api/v1/sites/1/error-groups?from=2010-01-01&to=2026-12-07", bearer("org1"))
	if resp.Code != http.StatusUnprocessableEntity || !strings.Contains(resp.Body.String(), "range must not exceed 3660 days") {
		t.Errorf("status = %d: %s", resp.Code, resp.Body)
	}
}

// A visitor-level filter needs visits:read on the site, as in runQuery: 403 visitor_data.
func TestListErrorGroupsVisitorLevel(t *testing.T) {
	eng := semantic.NewEngine(nil, semantic.DefaultCatalog(), time.Second) // never queried
	api := newTestAPIWith(t, Options{ErrorGroups: eng.ErrorGroups})
	resp := api.Get("/api/v1/sites/1/error-groups?filter=user_id%3D%3Dabc", bearer("org1"))
	if resp.Code != http.StatusForbidden || !strings.Contains(resp.Body.String(), "visitor_data") {
		t.Errorf("status = %d: %s", resp.Code, resp.Body)
	}
}

package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestGetPaths(t *testing.T) {
	vsites := fakeSites{
		1: {{ID: 1, OrgID: 1, Timezone: "Europe/Berlin"}, {ID: 3, OrgID: 1, Kind: sites.KindGroup, Timezone: "UTC"}},
		2: {{ID: 2, OrgID: 2, Timezone: "UTC"}},
	}
	tokens := map[string]authz.Principal{
		"viewer": {Kind: authz.KindUser, UserID: 1, OrgID: 1, AAL: 2, AuthTime: time.Now(),
			Cred:   authz.Credential{Type: authz.CredPersonalToken, ID: 9, Scopes: []authz.Permission{authz.StatsRead}},
			Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleViewer}}}},
	}
	var got semantic.PathsQuery
	var scope semantic.Scope
	var fail error
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{
		Sites: vsites, Version: "test", Catalog: semantic.DefaultCatalog(),
		Auth: auth.New(principalsFunc(func(tok string) (authz.Principal, bool) { p, ok := tokens[tok]; return p, ok }), nil),
		Paths: func(_ context.Context, s semantic.Scope, q semantic.PathsQuery) (*semantic.Paths, error) {
			got, scope = q, s
			if fail != nil {
				return nil, fail
			}
			return &semantic.Paths{Mode: semantic.PathsStart, Page: q.StartPage, Visits: 2, Steps: []semantic.PathStep{{Step: 1, Visits: 2, DropOff: 2,
				Nodes: []semantic.PathNode{{Page: q.StartPage, Visits: 2, DropOff: 2}}, Links: []semantic.PathLink{}}}}, nil
		},
	}))
	body := map[string]any{"from": "2026-11-01", "to": "2026-11-30", "start_page": "/pricing", "steps": 4}
	r := api.Post("/api/v1/sites/1/paths", bearer("viewer"), body)
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"nodes":[{"page":"/pricing","visits":2,"drop_off":2}]`) {
		t.Fatalf("status = %d: %s", r.Code, r.Body)
	}
	if got.Timezone != "Europe/Berlin" || got.StartPage != "/pricing" || got.Steps != 4 || scope.OrgID != 1 || len(scope.SiteIDs) != 1 || scope.SiteIDs[0] != 1 || scope.VisitorLevel {
		t.Errorf("engine got %+v in %+v", got, scope)
	}
	for name, tc := range map[string]struct {
		site int
		err  error
		want int
	}{
		"group":         {3, nil, http.StatusBadRequest},
		"foreign site":  {2, nil, http.StatusNotFound},
		"invalid":       {1, semantic.ErrInvalidQuery, http.StatusUnprocessableEntity},
		"visitor-level": {1, semantic.ErrVisitorLevel, http.StatusForbidden},
		"busy":          {1, querylimit.ErrBusy, http.StatusTooManyRequests},
		"timeout":       {1, context.DeadlineExceeded, http.StatusGatewayTimeout},
	} {
		fail = tc.err
		if r := api.Post("/api/v1/sites/"+strconv.Itoa(tc.site)+"/paths", bearer("viewer"), body); r.Code != tc.want {
			t.Errorf("%s: status = %d, want %d: %s", name, r.Code, tc.want, r.Body)
		}
	}
	if r := api.Post("/api/v1/sites/1/paths", body); r.Code != http.StatusUnauthorized {
		t.Errorf("no token = %d", r.Code)
	}
}

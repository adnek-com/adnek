package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
)

// TestAuthorizeSites: the site-access rule REST and MCP share (API-9). Missing and foreign sites are refusals with
// their id; two orgs are ErrMixedOrgs only when every site is allowed, so a foreign site is never revealed.
func TestAuthorizeSites(t *testing.T) {
	store := fakeSites{1: {{ID: 1, OrgID: 1}, {ID: 3, OrgID: 1}}, 2: {{ID: 2, OrgID: 2}}}
	p := svcToken(1, authz.StatsRead)
	both := authz.Principal{Kind: authz.KindUser, UserID: 1, AAL: 2, AuthTime: time.Now(), Cred: authz.Credential{Type: authz.CredSession},
		Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin}, 2: {Role: authz.RoleAdmin}}}} // a member of both
	ctx := context.Background()
	if list, err := AuthorizeSites(ctx, store, p, authz.StatsRead, []uint32{3, 1}); err != nil || len(list) != 2 || list[0].ID != 3 {
		t.Errorf("own sites: %v %v", list, err)
	}
	for _, c := range []struct {
		p    authz.Principal
		ids  []uint32
		id   uint32
		want authz.Outcome
	}{
		{p, []uint32{1, 9}, 9, authz.NotFound}, // no such site
		{p, []uint32{1, 2}, 2, authz.NotFound}, // another org's: as missing, before any mixed-org answer
	} {
		var r *SiteRefusal
		if _, err := AuthorizeSites(ctx, store, c.p, authz.StatsRead, c.ids); !errors.As(err, &r) || r.ID != c.id || r.Decision.Outcome != c.want {
			t.Errorf("%v: %v, want a refusal of %d", c.ids, err, c.id)
		}
	}
	if _, err := AuthorizeSites(ctx, store, both, authz.StatsRead, []uint32{1, 2}); !errors.Is(err, ErrMixedOrgs) {
		t.Errorf("two readable orgs: %v, want ErrMixedOrgs", err)
	}
	// The count is checked before the lookup and the authorization per id, for REST and MCP alike.
	if _, err := AuthorizeSites(ctx, store, p, authz.StatsRead, nil); !errors.Is(err, ErrSiteCount) {
		t.Errorf("no ids: %v, want ErrSiteCount", err)
	}
	if _, err := AuthorizeSites(ctx, store, p, authz.StatsRead, make([]uint32, semantic.MaxSites+1)); !errors.Is(err, ErrSiteCount) {
		t.Errorf("%d ids: %v, want ErrSiteCount", semantic.MaxSites+1, err)
	}
}

// TestErrorGroupsPeriod: list_error_groups and GET …/error-groups default and check alike (MCPA-5).
func TestErrorGroupsPeriod(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Berlin")
	now := time.Date(2026, 12, 22, 23, 30, 0, 0, time.UTC) // already the 23rd in Berlin
	from, to, err := ErrorGroupsPeriod("", "", "", loc, now)
	if err != nil || from.Format(time.DateOnly) != "2026-11-24" || to.Format(time.DateOnly) != "2026-12-24" || to.Location() != loc {
		t.Errorf("defaults: %v..%v %v, want the 30 days up to today in the site's time zone", from, to, err)
	}
	for _, in := range [][3]string{{"", "", "mobile"}, {"x", "", ""}, {"", "2026-13-01", ""}} {
		if _, _, err := ErrorGroupsPeriod(in[0], in[1], in[2], loc, now); !errors.Is(err, semantic.ErrInvalidQuery) {
			t.Errorf("%q: %v, want ErrInvalidQuery", in, err)
		}
	}
}

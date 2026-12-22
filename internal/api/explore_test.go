package api

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/adnek-com/adnek/internal/sites"
)

type fakeGroups struct {
	members map[uint32][]uint32
	sites   []sites.Site
}

func (f fakeGroups) Groups(context.Context, uint32) (map[uint32][]uint32, error) {
	return f.members, nil
}

func (f fakeGroups) GroupsByIDs(_ context.Context, ids []uint32) (map[uint32][]uint32, error) {
	out := map[uint32][]uint32{}
	for _, id := range ids {
		if m, ok := f.members[id]; ok {
			out[id] = m
		}
	}
	return out, nil
}

func (f fakeGroups) SitesByIDs(_ context.Context, ids []uint32) ([]sites.Site, error) {
	return slices.DeleteFunc(slices.Clone(f.sites), func(s sites.Site) bool { return !slices.Contains(ids, s.ID) }), nil
}

func (f fakeGroups) ListSitesByOrg(context.Context, uint32) ([]sites.Site, error) {
	return f.sites, nil
}

func TestGroupExpansion(t *testing.T) {
	all := []sites.Site{{ID: 1, OrgID: 1}, {ID: 2, OrgID: 1}, {ID: 3, OrgID: 1}, {ID: 9, OrgID: 1, Kind: sites.KindGroup}, {ID: 8, OrgID: 1}}
	f := fakeGroups{members: map[uint32][]uint32{9: {1, 2}, 8: {2, 3}}, sites: all}
	readable := func(s sites.Site) bool { return s.ID != 3 }
	byID := func(ids ...uint32) []sites.Site {
		return slices.DeleteFunc(slices.Clone(all), func(s sites.Site) bool { return !slices.Contains(ids, s.ID) })
	}

	// A roll-up next to one of its members: members once, in order.
	got, ok, err := sites.ExpandGroups(t.Context(), f, f, byID(1, 9), readable)
	if err != nil || !ok || len(got) != 2 || got[0].ID != 1 || got[1].ID != 2 {
		t.Errorf("expand = %v %v %v", got, ok, err)
	}
	// Plain sites stay as they are.
	if got, ok, err := sites.ExpandGroups(t.Context(), f, f, byID(1), readable); err != nil || ok || len(got) != 1 {
		t.Errorf("plain = %v %v %v", got, ok, err)
	}
	// One unreadable member denies the whole roll-up: never a partial number.
	if _, _, err := sites.ExpandGroups(t.Context(), f, f, byID(8), readable); !errors.Is(err, sites.ErrGroupMemberDenied) {
		t.Errorf("unreadable member: %v", err)
	}
	// Listing hides that roll-up and marks the other.
	marked := MarkGroups(t.Context(), f, f, 1, byID(1, 8, 9), readable)
	if len(marked) != 2 || marked[1].Kind != sites.KindGroup || marked[1].ID != 9 || !slices.Equal(*marked[1].SiteIDs, []uint32{1, 2}) {
		t.Errorf("marked = %+v", marked)
	}
}

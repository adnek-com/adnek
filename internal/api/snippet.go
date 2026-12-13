package api

import (
	"context"
	"log/slog"
	"slices"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// snippet is the tracking snippet of site s (sites.Snippet) for getSite, or "" when its privacy settings cannot
// be read: a snippet without the consent attributes would be wrong, not just incomplete.
func (h *handlers) snippet(ctx context.Context, s sites.Site) string {
	ctx = authz.WithTenant(ctx, s.OrgID)
	if h.o.Privacy != nil {
		p, err := h.o.Privacy.GetPrivacy(ctx, s.OrgID, s.ID)
		if err != nil {
			slog.ErrorContext(ctx, "snippet: privacy", "err", err)
			return ""
		}
		s.Privacy = &p
	}
	org, err := h.o.Sites.ListSitesByOrg(ctx, s.OrgID)
	if err != nil {
		slog.ErrorContext(ctx, "snippet: sites", "err", err)
		return ""
	}
	var group *sites.Group
	if h.o.SiteGroups != nil {
		groups, err := h.o.SiteGroups.ListGroups(ctx, s.OrgID)
		if err != nil {
			slog.ErrorContext(ctx, "snippet: site groups", "err", err)
			return ""
		}
		if i := slices.IndexFunc(groups, func(g sites.Group) bool { return slices.Contains(g.SiteIDs, s.ID) }); i >= 0 {
			group = &groups[i]
		}
	}
	return sites.Snippet(h.o.BaseURL, s, org, group)
}

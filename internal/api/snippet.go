package api

import (
	"context"
	"log/slog"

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
	var shared []string
	if h.o.CrossSite != nil && s.CrossSite {
		v, err := h.o.CrossSite.OrgCrossSite(ctx, s.OrgID)
		if err == nil && v.Consented {
			shared, err = h.o.CrossSite.CrossSiteHosts(ctx, s.OrgID)
		}
		if err != nil {
			slog.ErrorContext(ctx, "snippet: cross-site visitors", "err", err)
			return ""
		}
	}
	return sites.Snippet(h.o.BaseURL, s, org, shared)
}

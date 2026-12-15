//go:build integration

package postgres

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// TestIntegrationEmbedProfileState: a profile lists its sites in the trash (Trashed) without losing them, records its
// last use at most once a minute, and a key's first-seen time never moves.
func TestIntegrationEmbedProfileState(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := db.AddSite(ctx, org.ID, sites.Site{Name: "A", Domain: "a.example"})
	b, _ := db.AddSite(ctx, org.ID, sites.Site{Name: "B", Domain: "b.example"})
	p, err := db.CreateEmbedProfile(ctx, iam.EmbedProfile{OrgID: org.ID, Name: "P", SiteIDs: []uint32{a.ID, b.ID},
		FilterDimension: "props.srv_customer_id", Tools: iam.EmbedTools, Classes: []string{"aggregate"}, TTLMinutes: 15,
		QuotaPerMin: 20, Enabled: true})
	if err != nil || p.LastUsedAt != nil || len(p.Trashed) != 0 {
		t.Fatalf("created %+v %v", p, err)
	}
	if err := db.TrashSite(ctx, org.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := db.EmbedProfile(ctx, org.ID, p.ID); err != nil || !slices.Equal(got.Trashed, []uint32{a.ID}) ||
		!slices.Equal(got.SiteIDs, []uint32{a.ID, b.ID}) || !slices.Equal(got.LiveSiteIDs(), []uint32{b.ID}) {
		t.Errorf("with a site in the trash: %+v %v", got, err)
	}
	if err := db.TouchEmbedProfile(ctx, org.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	first, _ := db.EmbedProfile(ctx, org.ID, p.ID)
	if first.LastUsedAt == nil {
		t.Fatal("last use not recorded")
	}
	_ = db.TouchEmbedProfile(ctx, org.ID, p.ID)
	if again, _ := db.EmbedProfile(ctx, org.ID, p.ID); !again.LastUsedAt.Equal(*first.LastUsedAt) {
		t.Errorf("last use moved within a minute: %v -> %v", first.LastUsedAt, again.LastUsedAt)
	}

	fp := strings.Repeat("ab", 32)
	seen, err := db.KeyFirstSeen(ctx, fp)
	if err != nil || time.Since(seen) > time.Minute {
		t.Fatalf("first seen %v %v", seen, err)
	}
	time.Sleep(10 * time.Millisecond)
	if again, err := db.KeyFirstSeen(ctx, fp); err != nil || !again.Equal(seen) {
		t.Errorf("first seen moved on a restart: %v -> %v (%v)", seen, again, err)
	}
}

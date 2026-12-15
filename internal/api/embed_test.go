package api

import (
	"context"
	"errors"
	"testing"

	"github.com/adnek-com/adnek/internal/iam"
)

// TestSavedEmbedProfileLegacy: the legacy srv_ check answers found or unknown; a failed or timed-out check is never
// reported as clean.
func TestSavedEmbedProfileLegacy(t *testing.T) {
	p := iam.EmbedProfile{OrgID: 1, SiteIDs: []uint32{1}, FilterDimension: "visit_props.srv_customer_id"}
	for name, tc := range map[string]struct {
		found bool
		err   error
		check bool
		want  string
	}{
		"found":           {found: true, check: true, want: LegacyFound},
		"none":            {check: true, want: ""},
		"check failed":    {err: errors.New("timeout"), check: true, want: LegacyUnknown},
		"deadline":        {err: context.DeadlineExceeded, check: true, want: LegacyUnknown},
		"no check wanted": {found: true, want: ""},
	} {
		var key string
		h := &handlers{o: Options{LegacyServerProps: func(_ context.Context, _ uint32, _ []uint32, k string) (bool, error) {
			key = k
			return tc.found, tc.err
		}}}
		if got := h.savedEmbedProfile(t.Context(), p, tc.check).LegacyData; got != tc.want {
			t.Errorf("%s: legacy_data %q, want %q", name, got, tc.want)
		}
		if tc.check && key != "srv_customer_id" {
			t.Errorf("%s: checked key %q", name, key)
		}
	}
}

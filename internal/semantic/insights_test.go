package semantic

import (
	"context"
	"errors"
	"testing"
)

func TestRunInsights(t *testing.T) {
	cat := DefaultCatalog()
	// Fake runner: totals 1000 → 1100; channel values with a big riser, a faller and noise below the floor.
	run := func(_ context.Context, _ Scope, q Query) (*Result, error) {
		cur := q.From == "2026-12-08"
		if len(q.Dimensions) == 0 {
			if cur {
				return &Result{Rows: [][]any{{uint64(1100)}}}, nil
			}
			return &Result{Rows: [][]any{{uint64(1000)}}}, nil
		}
		if cur {
			return &Result{Rows: [][]any{{"search", uint64(700)}, {"social", uint64(200)}, {"email", uint64(3)}, {"ai", uint64(197)}}}, nil
		}
		return &Result{Rows: [][]any{{"search", uint64(500)}, {"social", uint64(400)}, {"email", uint64(1)}, {"ai", uint64(99)}}}, nil
	}
	res, err := cat.RunInsights(t.Context(), run, Scope{OrgID: 1, SiteIDs: []uint32{1}},
		InsightsQuery{SiteIDs: []uint32{1}, From: "2026-12-08", To: "2026-12-14", Dimensions: []string{"channel"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.CompareFrom != "2026-12-01" || res.CompareTo != "2026-12-07" || *res.ChangePct != 10 || res.MinVolume != 11 {
		t.Errorf("header = %+v", res)
	}
	d := res.Dimensions[0]
	if len(d.Risers) != 2 || d.Risers[0].Value != "search" || d.Risers[0].Change != 200 || *d.Risers[0].Contribution != 200 {
		t.Errorf("risers = %+v", d.Risers)
	}
	if len(d.Fallers) != 1 || d.Fallers[0].Value != "social" || *d.Fallers[0].ChangePct != -50 {
		t.Errorf("fallers = %+v", d.Fallers)
	}
	if len(d.Relative) != 3 || d.Relative[0].Value != "ai" { // email (noise) is left out
		t.Errorf("relative = %+v", d.Relative)
	}

	if _, err := cat.RunInsights(t.Context(), run, Scope{}, InsightsQuery{From: "2026-12-08", To: "2026-12-14", Metric: "bounce_rate"}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("ratio metric: %v", err)
	}
}

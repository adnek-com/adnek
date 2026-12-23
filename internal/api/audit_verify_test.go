package api

import (
	"context"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
)

type verifyLog struct {
	calls int
	at    time.Time
	f     audit.Filter
}

func (v *verifyLog) ListAuditEvents(_ context.Context, f audit.Filter) ([]audit.Record, error) {
	v.f = f
	return []audit.Record{{ID: 41, OccurredAt: v.at, Event: audit.Event{OrgID: 7, Action: "member.added"}}}, nil
}
func (v *verifyLog) AuditOrgs(context.Context) ([]audit.Org, error) { return nil, nil }
func (v *verifyLog) VerifyAuditChain(_ context.Context, org uint32) (audit.ChainStatus, error) {
	v.calls++
	return audit.ChainStatus{Chains: 1, Events: 9, LastSeq: 9, Break: &audit.ChainBreak{OrgID: org, Seq: 4, EventID: 41,
		OccurredAt: v.at, Reason: audit.BreakAltered}}, nil
}

// The chain check reads every chained event, so it runs once per chain within auditVerifyTTL; a break carries the
// event it names, which the audit pane opens.
func TestAuditVerifyCachedWithEvent(t *testing.T) {
	log := &verifyLog{at: time.Date(2026, 12, 1, 10, 0, 0, 123456000, time.UTC)}
	h := &handlers{o: Options{AuditLog: log}}
	for range 3 {
		out, err := h.auditVerify(t.Context(), 7, false)
		if err != nil {
			t.Fatal(err)
		}
		if b := out.Body.Break; out.Body.OK || b == nil || b.Event == nil || b.Event.ID != 41 || b.Event.Action != "member.added" {
			t.Fatalf("break = %+v", b)
		}
	}
	if log.calls != 1 {
		t.Fatalf("VerifyAuditChain ran %d times, want 1", log.calls)
	}
	if f := log.f; f.OrgID != 7 || f.AllOrgs || !f.From.Equal(log.at) || !f.BeforeAt.Equal(log.at) || f.BeforeID != 42 || f.Limit != 1 {
		t.Fatalf("event lookup filter = %+v", f)
	}
	if _, err := h.auditVerify(t.Context(), 8, false); err != nil || log.calls != 2 {
		t.Fatalf("another chain: calls %d, %v", log.calls, err)
	}
}

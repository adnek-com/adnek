package api

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
)

const testRecording = "6f1c2d3e-4a5b-4c6d-8e7f-0123456789ab"

type fakeRecordings struct{ q semantic.RecordingsQuery }

func (f *fakeRecordings) Recordings(_ context.Context, _, _ uint32, q semantic.RecordingsQuery) (*semantic.RecordingList, error) {
	f.q = q
	return &semantic.RecordingList{Recordings: []semantic.Recording{{ID: testRecording, Paths: []string{"/"}}}}, nil
}

func (f *fakeRecordings) Recording(_ context.Context, _, _ uint32, id string) (*semantic.Recording, uint64, error) {
	if id != testRecording {
		return nil, 0, semantic.ErrVisitNotFound
	}
	return &semantic.Recording{ID: id, Paths: []string{"/"}}, 0xabc, nil
}

func (f *fakeRecordings) WriteEvents(_ context.Context, w io.Writer, _, _ uint32, id uuid.UUID) error {
	_, err := io.WriteString(w, `[{"type":4}]`)
	return err
}

// TestRecordingsAccess: visits:read gate as for the visits log; the events only to a browser session; audited.
func TestRecordingsAccess(t *testing.T) {
	rsites := fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "Europe/Berlin", VisitorLogEnabled: true}, {ID: 3, OrgID: 1}}}
	user := func(role authz.OrgRole, cred authz.CredType, scopes ...authz.Permission) authz.Principal {
		return authz.Principal{Kind: authz.KindUser, UserID: 1, OrgID: 1, AAL: 2, AuthTime: time.Now(),
			Cred:   authz.Credential{Type: cred, ID: 9, Scopes: scopes},
			Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: role}}}}
	}
	tokens := map[string]authz.Principal{
		"admin":   user(authz.RoleAdmin, authz.CredPersonalToken, authz.VisitsRead),
		"session": user(authz.RoleAdmin, authz.CredSession),
		"analyst": user(authz.RoleAnalyst, authz.CredPersonalToken, authz.VisitsRead),
	}
	log := &auditLog{}
	hasher, _ := audit.NewIDHasher(make([]byte, 32))
	fr := &fakeRecordings{}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{
		Sites: rsites, Version: "test", Recordings: fr, RecordingPlayer: fr, Audit: &audit.Writer{Store: log}, AuditIDs: hasher,
		Auth: auth.New(principalsFunc(func(tok string) (authz.Principal, bool) { p, ok := tokens[tok]; return p, ok }), nil),
	}))
	base := "/api/v1/sites/1/recordings"
	for name, tc := range map[string]struct {
		tok, url string
		want     int
		body     string
	}{
		"list":                 {"admin", base + "?from=2026-03-01&to=2026-03-31&filter=country%3D%3DDE&min_duration=30", http.StatusOK, testRecording},
		"one":                  {"admin", base + "/" + testRecording, http.StatusOK, `"paths":["/"]`},
		"unknown":              {"admin", base + "/" + uuid.NewString(), http.StatusNotFound, ""},
		"no visitor data":      {"analyst", base, http.StatusForbidden, "add-on"},
		"visitor log off":      {"admin", "/api/v1/sites/3/recordings", http.StatusForbidden, "turned off"},
		"events via token":     {"admin", base + "/" + testRecording + "/events", http.StatusNotFound, ""},
		"events in a session":  {"session", base + "/" + testRecording + "/events", http.StatusOK, `[{"type":4}]`},
		"events, no add-on":    {"analyst", base + "/" + testRecording + "/events", http.StatusForbidden, ""},
		"events of no such id": {"session", base + "/nope/events", http.StatusNotFound, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := api.Get(tc.url, bearer(tc.tok))
			if r.Code != tc.want || !strings.Contains(r.Body.String(), tc.body) {
				t.Errorf("status = %d, want %d (%q): %s", r.Code, tc.want, tc.body, r.Body)
			}
		})
	}
	if fr.q.Timezone != "Europe/Berlin" || fr.q.MinDuration != 30 || len(fr.q.Filters) != 1 {
		t.Errorf("query = %+v", fr.q)
	}
	var replay *audit.Event
	for i, e := range log.evs {
		if e.TargetType == "recording" && e.Details["view"] == "replay" {
			replay = &log.evs[i]
		}
	}
	if replay == nil || replay.TargetID != hasher.Hash(1, "0000000000000abc") {
		t.Errorf("replay audit = %+v", replay)
	}
}

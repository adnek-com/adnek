package mcpserver

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// The write tools of P2 (MCP concept §7): each checks the caller's access, reads the current state for adnek's diff
// and plans the /api/v1 requests; writes.go releases and runs them. Their input structs are the field allowlists.

const writeNote = " Every change takes dry_run (see the diff first, nothing changes) and client_ref (idempotency key). " +
	"Results: status done; confirmation_required (ask the user, then repeat the call with confirm_token); approval_pending " +
	"(give the user approval_url, poll get_approval)."

const (
	createAnnotationDescription = "Annotate a day (or a range) on a site's charts, e.g. a deploy, a release, a campaign start or an outage, so people and agents can relate changes in the numbers to it. " +
		"Shared notes (visibility org) need annotations:write; the organization's MCP policy must allow changes. Runs directly (tier T0)." + writeNote
	saveSegmentDescription = "Save a segment (a named filter in the Matomo segment syntax, e.g. country==DE;device_type==mobile) for a site, or change one (id). " +
		"private (default): only you, runs directly (T0); org: shared with everyone who can read the site, needs segments:write and a confirmation (T1)." + writeNote
	saveGoalDescription = "Create a goal of a site, or change one (id): what converts (match_type, match_value), optional revenue (value) and, for event goals, property conditions. " +
		"Goals apply retroactively to the whole history. Needs goals:write and a confirmation (T1)." + writeNote
	deleteGoalDescription = "Delete a goal of a site; its reports are gone (archive it with save_goal instead to keep them). " +
		"Needs goals:write and a person's approval in adnek (T2)." + writeNote
	createSiteDescription = "Add a website or app to your organization and get its tracking snippet (result.snippet). " +
		"Needs sites:create and a confirmation (T1). Pass a client_ref so a retry never adds it twice; then call get_tracking_setup and verify_install." + writeNote
)

// SaveSegmentInput is the argument of save_segment.
type SaveSegmentInput struct {
	ID          int64  `json:"id,omitempty" jsonschema:"Change this segment (id from list_segments); omit to save a new one."`
	SiteID      uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites) the segment is for."`
	AllSites    bool   `json:"all_sites,omitempty" jsonschema:"New segments: offer it on every site of the organization."`
	Name        string `json:"name" jsonschema:"Display name, 1-100 characters."`
	Description string `json:"description,omitempty" jsonschema:"Optional note, at most 500 characters."`
	Filter      string `json:"filter" jsonschema:"Matomo segment syntax, e.g. country==DE,country==AT;device_type==mobile (, = OR, ; = AND)."`
	Visibility  string `json:"visibility,omitempty" jsonschema:"private (default): only you; org: everyone who can read the site."`
	WriteOptions
}

// SaveGoalInput is the argument of save_goal.
type SaveGoalInput struct {
	ID         int64                 `json:"id,omitempty" jsonschema:"Change this goal (id from list_goals); omit to create one."`
	SiteID     uint32                `json:"site_id" jsonschema:"The website or app (site_id from list_sites)."`
	Name       string                `json:"name" jsonschema:"Display name, unique per site, 1-100 characters."`
	MatchType  string                `json:"match_type" jsonschema:"path_equals, path_starts_with, path_contains, path_matches (* = any characters), event_name, visit_duration (seconds), pages_per_visit or manual."`
	MatchValue string                `json:"match_value,omitempty" jsonschema:"The path (starting with /) or event name, or the number of seconds or pageviews; omit for manual goals."`
	Value      *float64              `json:"value,omitempty" jsonschema:"Revenue per conversion in the site currency; 0 for none."`
	Conditions []sites.PropCondition `json:"conditions,omitempty" jsonschema:"event_name goals only: up to 5 custom property conditions, all must match."`
	ValueMode  string                `json:"value_mode,omitempty" jsonschema:"fixed (default) or event (event_name goals: the value sent with the event)."`
	WriteOptions
}

// DeleteGoalInput is the argument of delete_goal.
type DeleteGoalInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website or app (site_id from list_sites)."`
	ID     int64  `json:"id" jsonschema:"The goal (id from list_goals)."`
	WriteOptions
}

// CreateSiteInput is the argument of create_site.
type CreateSiteInput struct {
	Kind     string   `json:"kind,omitempty" jsonschema:"website (default) or app."`
	Name     string   `json:"name" jsonschema:"Display name, 1-100 characters."`
	Domain   string   `json:"domain" jsonschema:"Websites: the host name, e.g. shop.example.com; apps: the bundle id or package name."`
	Timezone string   `json:"timezone" jsonschema:"IANA time zone of the reports, e.g. Europe/Berlin."`
	Currency string   `json:"currency" jsonschema:"ISO 4217 code of revenue values, e.g. EUR."`
	Preset   string   `json:"preset,omitempty" jsonschema:"Websites: blog (default), shop, saas or landing; seeds the features."`
	Features []string `json:"features,omitempty" jsonschema:"Features to turn on instead of the preset's, e.g. [\"ecommerce\",\"funnels\"]."`
	WriteOptions
}

func planAnnotation(t tools, ctx context.Context, p authz.Principal, in CreateAnnotationInput) (plan, error) {
	vis := in.Visibility
	if vis == "" {
		vis = sites.SegmentOrg
	}
	perm := authz.AnnotationsWrite
	if vis == sites.SegmentPrivate {
		perm = authz.StatsRead
	}
	list, err := t.sitesOf(ctx, p, perm, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	body := api.AnnotationFields{SiteID: s.ID, Day: in.Day, EndDay: in.EndDay, Note: in.Note, Visibility: vis}
	return plan{tier: T0, orgID: s.OrgID, summary: "Annotate " + in.Day + " on " + s.Name,
		change: approval.Change{Perm: perm, Diff: approval.Diff{Action: "create", Object: "annotation", Label: in.Day, SiteID: s.ID,
			Fields: fieldsOf(nil, body)}, Requests: []approval.Request{{Method: http.MethodPost, Path: "/api/v1/annotations", Body: jsonBody(body)}}},
	}, nil
}

func planSegment(t tools, ctx context.Context, p authz.Principal, in SaveSegmentInput) (plan, error) {
	if in.ID != 0 {
		return planSegmentChange(t, ctx, p, in)
	}
	vis := cmp.Or(in.Visibility, sites.SegmentPrivate)
	tier, perm := shared(vis, authz.SegmentsWrite)
	list, err := t.sitesOf(ctx, p, perm, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	body := api.SegmentFields{SiteID: s.ID, AllSites: in.AllSites, Name: in.Name, Description: in.Description, Filter: in.Filter, Visibility: vis}
	return plan{tier: tier, orgID: s.OrgID, summary: "Save the " + vis + " segment “" + in.Name + "” on " + s.Name,
		change: approval.Change{Perm: perm, Diff: approval.Diff{Action: "create", Object: "segment", Label: in.Name, SiteID: s.ID,
			Fields: fieldsOf(nil, body)}, Requests: []approval.Request{{Method: http.MethodPost, Path: "/api/v1/segments", Body: jsonBody(body)}}},
	}, nil
}

// planSegmentChange plans a change of segment in.ID, which must be on site in.SiteID (or on every site): visibility
// omitted keeps it; changing a shared segment, or sharing one, is a shared change (T1, segments:write).
func planSegmentChange(t tools, ctx context.Context, p authz.Principal, in SaveSegmentInput) (plan, error) {
	if t.o.Segments == nil {
		return plan{}, errors.New("segments are not available")
	}
	notFound := notFoundIn("segment", in.ID, "list_segments")
	old, err := t.o.Segments.GetSegment(ctx, p.OrgID, in.ID)
	switch {
	case errors.Is(err, sites.ErrSegmentNotFound):
		return plan{}, notFound
	case err != nil:
		slog.ErrorContext(ctx, "get segment", "err", err)
		return plan{}, unavailable("could not read the segment")
	case old.SiteID != nil && *old.SiteID != in.SiteID, old.Visibility == sites.SegmentPrivate && !old.OwnedBy(api.SegmentOwner(p)):
		return plan{}, notFound
	}
	vis := cmp.Or(in.Visibility, old.Visibility)
	tier, perm := shared(sharedEither(old.Visibility, vis), authz.SegmentsWrite)
	sitePerm := perm
	if old.SiteID == nil {
		sitePerm = authz.StatsRead // an all-sites segment: perm on the org, as the REST API checks it
	}
	list, err := t.sitesOf(ctx, p, sitePerm, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s, siteID := list[0], in.SiteID
	if old.OrgID != s.OrgID {
		return plan{}, notFound
	}
	if old.SiteID == nil {
		siteID = 0
		if d := authz.Decide(p, perm, authz.Org(s.OrgID)); !d.Allowed() {
			return plan{}, denied(d, 0)
		}
	}
	before := api.SegmentPatch{Name: &old.Name, Description: &old.Description, Filter: &old.Filter, Visibility: &old.Visibility}
	after := api.SegmentPatch{Name: &in.Name, Description: &in.Description, Filter: &in.Filter, Visibility: &vis}
	patch := after
	if in.Visibility == "" {
		patch.Visibility = nil
	}
	return plan{tier: tier, orgID: s.OrgID, summary: "Change the segment “" + old.Name + "”",
		change: approval.Change{Perm: perm, Diff: approval.Diff{Action: "update", Object: "segment", Label: old.Name, SiteID: siteID,
			Fields: fieldsOf(before, after)}, Requests: []approval.Request{{Method: http.MethodPatch,
			Path: "/api/v1/segments/" + strconv.FormatInt(in.ID, 10), Body: jsonBody(patch)}}},
	}, nil
}

// goalOf finds goal id of site s (for diffs); a deniedError when there is none.
func (t tools) goalOf(ctx context.Context, s sites.Site, id int64) (sites.Goal, error) {
	if t.o.Goals == nil {
		return sites.Goal{}, errors.New("goals are not available")
	}
	list, err := t.o.Goals.ListGoalsBySite(ctx, s.OrgID, s.ID)
	if err != nil {
		slog.ErrorContext(ctx, "list goals", "err", err)
		return sites.Goal{}, unavailable("could not read the goals")
	}
	i := slices.IndexFunc(list, func(g sites.Goal) bool { return g.ID == id })
	if i < 0 {
		return sites.Goal{}, deniedError("goal " + strconv.FormatInt(id, 10) + " not found on site " + strconv.FormatUint(uint64(s.ID), 10) + "; call list_goals")
	}
	return list[i], nil
}

func planGoal(t tools, ctx context.Context, p authz.Principal, in SaveGoalInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.GoalsWrite, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	fields := api.GoalFields{Name: in.Name, MatchType: in.MatchType, MatchValue: in.MatchValue, Value: in.Value,
		Conditions: in.Conditions, ValueMode: in.ValueMode}
	base := "/api/v1/sites/" + strconv.FormatUint(uint64(s.ID), 10) + "/goals"
	if in.ID == 0 {
		return plan{tier: T1, orgID: s.OrgID, summary: "Create the goal “" + in.Name + "” on " + s.Name,
			change: approval.Change{Perm: authz.GoalsWrite, Diff: approval.Diff{Action: "create", Object: "goal", Label: in.Name, SiteID: s.ID,
				Fields: fieldsOf(nil, fields)}, Requests: []approval.Request{{Method: http.MethodPost, Path: base, Body: jsonBody(fields)}}},
		}, nil
	}
	old, err := t.goalOf(ctx, s, in.ID)
	if err != nil {
		return plan{}, err
	}
	before := api.GoalFields{Name: old.Name, MatchType: old.MatchType, MatchValue: old.MatchValue, Value: old.Value,
		Conditions: old.Conditions, ValueMode: old.ValueMode}
	if in.ValueMode == "" {
		fields.ValueMode = old.ValueMode
	}
	patch := api.GoalPatch{Name: &fields.Name, MatchType: &fields.MatchType, MatchValue: &fields.MatchValue, Value: fields.Value,
		Conditions: &fields.Conditions, ValueMode: &fields.ValueMode}
	if fields.Value == nil { // no value: none
		zero := 0.0
		patch.Value = &zero
	}
	return plan{tier: T1, orgID: s.OrgID, summary: "Change the goal “" + old.Name + "” on " + s.Name,
		change: approval.Change{Perm: authz.GoalsWrite, Diff: approval.Diff{Action: "update", Object: "goal", Label: old.Name, SiteID: s.ID,
			Fields: fieldsOf(before, fields)}, Requests: []approval.Request{{Method: http.MethodPatch,
			Path: base + "/" + strconv.FormatInt(in.ID, 10), Body: jsonBody(patch)}}},
	}, nil
}

func planDeleteGoal(t tools, ctx context.Context, p authz.Principal, in DeleteGoalInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.GoalsWrite, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	old, err := t.goalOf(ctx, s, in.ID)
	if err != nil {
		return plan{}, err
	}
	before := api.GoalFields{Name: old.Name, MatchType: old.MatchType, MatchValue: old.MatchValue, Value: old.Value,
		Conditions: old.Conditions, ValueMode: old.ValueMode}
	fields := []approval.Field{}
	for _, f := range fieldsOf(nil, before) {
		fields = append(fields, approval.Field{Field: f.Field, Before: f.After})
	}
	// ponytail: T2 until goals have a soft delete (concept §7); then T1 like the other config deletions.
	return plan{tier: T2, orgID: s.OrgID, summary: "Delete the goal “" + old.Name + "” on " + s.Name,
		change: approval.Change{Perm: authz.GoalsWrite, Destructive: true, Diff: approval.Diff{Action: "delete", Object: "goal", Label: old.Name,
			SiteID: s.ID, Fields: fields}, Requests: []approval.Request{{Method: http.MethodDelete,
			Path: "/api/v1/sites/" + strconv.FormatUint(uint64(s.ID), 10) + "/goals/" + strconv.FormatInt(in.ID, 10)}}},
	}, nil
}

func planSite(_ tools, _ context.Context, p authz.Principal, in CreateSiteInput) (plan, error) {
	if in.Kind != "" && in.Kind != sites.KindWebsite && in.Kind != sites.KindApp {
		return plan{}, errors.New("kind must be website or app")
	}
	if d := authz.Decide(p, authz.SitesCreate, authz.Org(p.OrgID)); !d.Allowed() {
		return plan{}, denied(d, 0)
	}
	body := api.SiteCreate{OrgID: p.OrgID, Kind: in.Kind, Name: in.Name, Domain: in.Domain, Timezone: in.Timezone,
		Currency: in.Currency, Preset: in.Preset, Features: in.Features}
	shown := body
	shown.OrgID = 0
	return plan{tier: T1, orgID: p.OrgID, summary: "Add the " + siteKindName(in.Kind) + " “" + in.Name + "” (" + in.Domain + ")",
		change: approval.Change{Perm: authz.SitesCreate, Diff: approval.Diff{Action: "create", Object: "site", Label: in.Name,
			Fields: fieldsOf(nil, shown)}, Requests: []approval.Request{{Method: http.MethodPost, Path: "/api/v1/sites", Body: jsonBody(body)}}},
	}, nil
}

func siteKindName(kind string) string {
	if kind == sites.KindApp {
		return "app"
	}
	return "website"
}

// ProposeChange is one tool call of a proposal.
type ProposeChange struct {
	Tool      string         `json:"tool" jsonschema:"A write tool, e.g. create_annotation, save_goal, save_funnel, update_site or create_site (not apply_config_plan: list its changes here)."`
	Arguments map[string]any `json:"arguments" jsonschema:"Its arguments, as you would call it (without dry_run, client_ref and confirm_token)."`
}

// ProposeInput is the argument of propose.
type ProposeInput struct {
	Title     string              `json:"title" jsonschema:"What you propose, one line (1-200 characters)."`
	Rationale string              `json:"rationale" jsonschema:"Why, as plain text (at most 4000 characters): the numbers and what you expect. Links are not clickable."`
	Evidence  []approval.Evidence `json:"evidence,omitempty" jsonschema:"Up to 20 references to what you looked at: a tool and its arguments (e.g. a query) and a note."`
	Changes   []ProposeChange     `json:"changes,omitempty" jsonschema:"Optional changes in adnek (up to 20) that run when the supervisor approves the proposal."`
}

// ProposeOutput is the result of propose.
type ProposeOutput struct {
	Status      string          `json:"status" jsonschema:"approval_pending: the proposal waits in the supervisor's inbox."`
	ApprovalID  string          `json:"approval_id"`
	ApprovalURL string          `json:"approval_url"`
	ExpiresAt   time.Time       `json:"expires_at"`
	Changes     []approval.Diff `json:"changes" jsonschema:"adnek's diff of each change."`
}

const proposeDescription = "Propose something to the people responsible for this organization: a title, your rationale and " +
	"the evidence (tool calls or queries you ran), optionally with changes in adnek. It lands in their inbox in adnek as plain " +
	"text; changes run only when a person approves the proposal there (with your rights and theirs). Recommendations outside " +
	"adnek (budgets, prices) belong in title and rationale. Returns the approval id and link; poll get_approval."

func (t tools) propose(ctx context.Context, req *mcp.CallToolRequest, in ProposeInput) (*mcp.CallToolResult, ProposeOutput, error) {
	p, err := principal(req)
	if err != nil {
		return nil, ProposeOutput{}, err
	}
	switch {
	case len([]rune(in.Title)) < 1 || len([]rune(in.Title)) > 200:
		return nil, ProposeOutput{}, errors.New("title must have 1-200 characters")
	case len([]rune(in.Rationale)) > 4000:
		return nil, ProposeOutput{}, errors.New("rationale may have at most 4000 characters")
	case len(in.Evidence) > 20:
		return nil, ProposeOutput{}, errors.New("at most 20 evidence references")
	case len(in.Changes) > approval.MaxChanges:
		return nil, ProposeOutput{}, fmt.Errorf("at most %d changes per proposal", approval.MaxChanges)
	}
	for _, e := range in.Evidence {
		if b, _ := json.Marshal(e.Args); len(e.Tool) > 64 || len([]rune(e.Note)) > 500 || len(b) > 4000 {
			return nil, ProposeOutput{}, errors.New("an evidence reference is too long (tool 64, note 500, args 4000 characters)")
		}
	}
	out := ProposeOutput{Changes: []approval.Diff{}}
	var changes []approval.Change
	for i, c := range in.Changes {
		s := specs[c.Tool]
		if s == nil || s.bind.plan == nil || s.Name == "apply_config_plan" || s.single || (s.Offered != nil && !s.Offered(t.o)) {
			return nil, ProposeOutput{}, fmt.Errorf("changes[%d]: %q is not a write tool; propose a write tool such as save_goal or update_site (a plan: one change per write tool)", i, c.Tool)
		}
		if err := offered(p, s); err != nil { // the change as if called now: toolsets, classes
			return nil, ProposeOutput{}, fmt.Errorf("changes[%d]: %w", i, err)
		}
		raw, _ := json.Marshal(c.Arguments)
		pl, err := s.bind.plan(t, ctx, p, raw)
		if err != nil {
			return nil, ProposeOutput{}, fmt.Errorf("changes[%d] (%s): %w", i, c.Tool, err)
		}
		if pl.orgID != p.OrgID {
			return nil, ProposeOutput{}, fmt.Errorf("changes[%d]: not in this organization", i)
		}
		if !authz.Covers(p.Policies[p.OrgID].MCPScopeCeiling, s.Perm) {
			return nil, ProposeOutput{}, errWritesOff
		}
		pl.change.Tool, pl.change.Args = s.Name, callArgs(raw)
		changes = append(changes, pl.change)
		out.Changes = append(out.Changes, pl.change.Diff)
	}
	if err := limits.take(p, max(1, len(changes)), time.Now()); err != nil { // writes_per_hour (writes.go)
		return nil, ProposeOutput{}, err
	}
	res, err := t.requestApproval(ctx, p, approval.KindProposal, p.OrgID, in.Title, in.Rationale, in.Evidence, changes, WriteResult{})
	if err != nil {
		return nil, ProposeOutput{}, err
	}
	out.Status, out.ApprovalID, out.ApprovalURL, out.ExpiresAt = res.Status, res.ApprovalID, res.ApprovalURL, *res.ExpiresAt
	return nil, out, nil
}

// GetApprovalInput is the argument of get_approval.
type GetApprovalInput struct {
	ID string `json:"id" jsonschema:"The approval_id of an approval_pending result or of propose."`
}

// ApprovalOutput is the result of get_approval.
type ApprovalOutput struct {
	ID          string          `json:"id"`
	Kind        string          `json:"kind" jsonschema:"change or proposal"`
	Status      string          `json:"status" jsonschema:"open (waiting), approved (ran: see items), denied, expired, failed (approved, but a change failed: see items and error), stale (what a change would change was changed since you asked; nothing ran: check the current state and ask again)."`
	Title       string          `json:"title"`
	Changes     []approval.Diff `json:"changes"`
	Items       []approval.Item `json:"items,omitempty" jsonschema:"approved or failed: the outcome of each change, in order (done, failed or not_run)."`
	Error       string          `json:"error,omitempty"`
	ApprovalURL string          `json:"approval_url"`
	ExpiresAt   time.Time       `json:"expires_at"`
	DecidedAt   *time.Time      `json:"decided_at,omitempty"`
}

const getApprovalDescription = "The status of an approval or proposal this connection filed: open, approved (with the outcome of each change), denied, expired, failed or stale (changed since you asked; nothing ran). Poll it after approval_pending (every few seconds while a person is in the chat, else rarely)."

func (t tools) getApproval(ctx context.Context, req *mcp.CallToolRequest, in GetApprovalInput) (*mcp.CallToolResult, ApprovalOutput, error) {
	p, err := principal(req)
	if err != nil {
		return nil, ApprovalOutput{}, err
	}
	notFound := deniedError("approval " + in.ID + " not found; only approvals of this connection can be read")
	if in.ID == "" || len(in.ID) > 64 {
		return nil, ApprovalOutput{}, notFound
	}
	t.expireApprovals(ctx, p.OrgID)
	a, err := t.o.Approvals.Approval(ctx, p.OrgID, in.ID)
	if errors.Is(err, approval.ErrNotFound) || err == nil && (a.CredType != credType(p) || a.CredID != p.Cred.ID) {
		return nil, ApprovalOutput{}, notFound
	}
	if err != nil {
		slog.ErrorContext(ctx, "get approval", "err", err)
		return nil, ApprovalOutput{}, unavailable("could not read the approval")
	}
	out := ApprovalOutput{ID: a.ID, Kind: a.Kind, Status: a.Status, Title: a.Title, Changes: []approval.Diff{}, Error: a.Error,
		ApprovalURL: t.approvalURL(a.ID), ExpiresAt: a.ExpiresAt, DecidedAt: a.DecidedAt}
	for _, c := range a.Changes {
		out.Changes = append(out.Changes, c.Diff)
	}
	if len(a.Result) > 0 {
		_ = json.Unmarshal(a.Result, &out.Items) // approval.Item per change (internal/api approvals.go)
	}
	for i, it := range out.Items { // outbound: no recipients (a test send's deliveries without targets, addresses masked)
		if s := specs[it.Tool]; s != nil && s.Perm == authz.AlertsWrite {
			out.Items[i].Result = maskValue(approval.NarrowResult(it.Tool, it.Result))
		}
	}
	return nil, out, nil
}

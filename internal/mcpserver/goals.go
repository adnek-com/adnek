package mcpserver

import (
	"context"
	"errors"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// GoalStore lists the goals of one site of an org.
type GoalStore interface {
	ListGoalsBySite(ctx context.Context, orgID, siteID uint32) ([]sites.Goal, error)
}

// GoalsInput is the argument of list_goals.
type GoalsInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
}

// Goal is a goal with the metric ids that query accepts for it.
type Goal struct {
	sites.Goal
	Metrics []string `json:"metrics"`
}

// GoalsOutput is the result of list_goals.
type GoalsOutput struct {
	Goals []Goal `json:"goals"`
}

const goalsDescription = `List the conversion goals of a site: id, name, match_type (path_equals, path_starts_with, path_contains, path_matches (* = any characters): a pageview path; event_name: a custom event, optionally with conditions on its custom properties (key, op eq/neq/contains/starts_with, value; all must match); visit_duration / pages_per_visit: a visit of at least match_value seconds / pageviews; manual: the tracker goal command, event goal:<id>, revenue as sent), match_value, value (revenue per conversion in the site currency, null = none), value_mode (fixed, or event: revenue from the converting event's value, value as fallback), archived,
 and the per-goal metric ids for query.

Goals are evaluated on stored events at query time, so they cover the whole history (also before the goal was created). A visit converts a goal at most once.
In query use "conversions" / "conversion_rate" (visits that reached any active goal) or the per-goal ids goal:<id>:conversions, goal:<id>:conversion_rate (percent of visits) and goal:<id>:revenue. They combine with any dimension, e.g. ["channel"] or ["entry_page"].`

// addGoals registers list_goals when a goal store is configured.
func (t tools) addGoals(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.Goals == nil {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "list_goals", Title: "List goals", Annotations: ann, Description: goalsDescription,
	}, t.listGoals)
}

func (t tools) listGoals(ctx context.Context, req *mcp.CallToolRequest, in GoalsInput) (*mcp.CallToolResult, GoalsOutput, error) {
	_, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, GoalsOutput{}, err
	}
	goals, err := t.o.Goals.ListGoalsBySite(ctx, list[0].OrgID, in.SiteID)
	if err != nil {
		slog.ErrorContext(ctx, "list goals", "err", err)
		return nil, GoalsOutput{}, errors.New("could not list goals")
	}
	out := GoalsOutput{Goals: make([]Goal, len(goals))}
	for i, g := range goals {
		out.Goals[i] = Goal{Goal: g, Metrics: semantic.GoalMetricIDs(g.ID)}
	}
	return nil, out, nil
}

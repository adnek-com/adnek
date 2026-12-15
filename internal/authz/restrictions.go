package authz

import (
	"errors"
	"fmt"
	"slices"
)

// Write modes of a credential over MCP (MCP concept §6.3). read: no write tool is listed or callable. propose: every
// change that needs a confirmation (T1) needs an approval in adnek instead (T2). direct: T1 changes run after a
// confirmation. T0 writes (notes, private items, proposals) run directly in both.
const (
	WriteRead    = "read"
	WritePropose = "propose"
	WriteDirect  = "direct"
)

// MCPToolsets are the tool groups a credential can be restricted to (Restrictions.Toolsets); every MCP tool belongs
// to one (mcpserver registry).
var MCPToolsets = []string{"reporting", "state", "config", "tracking", "insights", "agent"}

// MCPDenyClasses are the data classes an org (OrgPolicy.MCPDenyClasses) or a credential (Restrictions.DenyClasses) can
// deny over MCP (semantic.Class*; aggregate is always allowed).
var MCPDenyClasses = []string{"visitor", "commerce", "error_text"}

// MaxRangeDays bounds Restrictions.MaxRangeDays (the semantic layer's longest period).
const MaxRangeDays = 3660

// Limits are a credential's request budgets over MCP; 0 = no limit of its own.
type Limits struct {
	PerMin        int `json:"per_min,omitempty" minimum:"0" doc:"Tool calls per minute; 0 = no limit of its own."`
	PerDay        int `json:"per_day,omitempty" minimum:"0" doc:"Tool calls per day (24 h); 0 = no limit of its own."`
	WritesPerHour int `json:"writes_per_hour,omitempty" minimum:"0" doc:"Calls of write tools per hour; 0 = no limit of its own."`
	// ReadBytesPerDay is a cost budget: the uncompressed bytes the ClickHouse queries of the credential's tool calls read
	// (semantic.Cost), counted after each call; once used up, calls are refused until the window ends.
	ReadBytesPerDay int64 `json:"read_bytes_per_day,omitempty" minimum:"0" doc:"Bytes the credential's queries may read per day (24 h from the first counted call; uncompressed, as ClickHouse counts them). Once used up, tool calls are refused until the day ends. 0 = no limit of its own."`
}

// Restrictions narrow what a token or OAuth grant may do over MCP (concept §6.3); they never widen the role, the
// scopes or the org's MCP policy. The zero value restricts nothing. They apply only when Principal.Via is ViaMCP.
type Restrictions struct {
	Toolsets    []string `json:"toolsets,omitempty" doc:"Only the tools of these toolsets (reporting, state, config, tracking, insights, agent) are listed and callable; empty = all."`
	DenyClasses []string `json:"deny_classes,omitempty" doc:"Data classes this credential cannot read over MCP, on top of the organization's: visitor, commerce (orders, revenue, subscriptions), error_text (error messages, stack traces)."`
	WriteMode   string   `json:"write_mode,omitempty" enum:"read,propose,direct" doc:"read: no write tools. propose: changes that need a confirmation need an approval in adnek instead. direct: they run after a confirmation. Empty = the default: propose for agent service accounts, direct otherwise."`
	// MaxRangeDays bounds the window a call asks for: from..to and, separately, compare_from..compare_to, together
	// with the days outside it that the result shows (attribution lookback, journeys window, retention follow-ups).
	// Baselines that only feed a figure (anomaly weeks, forecast history) do not count; fixed windows (verify_install,
	// health counts) are cut to it. Enforced in mcpserver (restrictions.go) and semantic.Scope.MaxRangeDays.
	MaxRangeDays int    `json:"max_range_days,omitempty" minimum:"0" maximum:"3660" doc:"Longest period one query may cover, in days; 0 = no limit of its own."`
	Limits       Limits `json:"limits,omitzero" doc:"Request budgets of this credential over MCP."`
	// RowFilter pins every query to one value of a dimension: embed tokens only (CredEmbed), set from the token by
	// iam.EmbedAuth, never stored or accepted from a request (json "-").
	RowFilter *RowFilter `json:"-"`
}

// RowFilter is an embed token's fixed filter: Dimension (a trusted dimension of its embed profile) equals Value (its
// subject). mcpserver turns it into semantic.Scope.RowFilter.
type RowFilter struct {
	Dimension, Value string
}

// ErrInvalidRestrictions wraps every Validate error.
var ErrInvalidRestrictions = errors.New("invalid restrictions")

// Validate checks the field values and removes duplicates.
func (r *Restrictions) Validate() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidRestrictions, fmt.Sprintf(format, a...))
	}
	for _, t := range r.Toolsets {
		if !slices.Contains(MCPToolsets, t) {
			return bad("unknown toolset %q (one of %v)", t, MCPToolsets)
		}
	}
	for _, c := range r.DenyClasses {
		if !slices.Contains(MCPDenyClasses, c) {
			return bad("unknown data class %q (one of %v)", c, MCPDenyClasses)
		}
	}
	if r.WriteMode != "" && r.WriteMode != WriteRead && r.WriteMode != WritePropose && r.WriteMode != WriteDirect {
		return bad("write_mode must be read, propose or direct")
	}
	if r.MaxRangeDays < 0 || r.MaxRangeDays > MaxRangeDays {
		return bad("max_range_days must be 0-%d", MaxRangeDays)
	}
	if r.Limits.PerMin < 0 || r.Limits.PerDay < 0 || r.Limits.WritesPerHour < 0 || r.Limits.ReadBytesPerDay < 0 {
		return bad("limits must not be negative")
	}
	slices.Sort(r.Toolsets)
	r.Toolsets = slices.Compact(r.Toolsets)
	slices.Sort(r.DenyClasses)
	r.DenyClasses = slices.Compact(r.DenyClasses)
	return nil
}

// Mode is the effective write mode: WriteMode, or direct when none is stored.
func (r Restrictions) Mode() string {
	if r.WriteMode == "" {
		return WriteDirect
	}
	return r.WriteMode
}

// DeniedClasses are the data classes p may not read in org orgID over MCP: the org's mcp_deny_classes and the
// credential's deny_classes. Nil when p is not ViaMCP.
func (p Principal) DeniedClasses(orgID uint32) []string {
	if p.Via != ViaMCP {
		return nil
	}
	out := append(slices.Clone(p.Policies[orgID].MCPDenyClasses), p.Cred.Restrictions.DenyClasses...)
	slices.Sort(out)
	return slices.Compact(out)
}

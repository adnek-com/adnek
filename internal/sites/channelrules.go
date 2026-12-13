package sites

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Custom channel rules: an org's ordered rules that map a visit's acquisition fields to a channel name of its own,
// read at query time as the dimension custom_channel (semantic/channels.go). The built-in channel stays unchanged.

// Fields a channel rule condition reads (visit-level, stamped from the visit's first action).
const (
	ChannelFieldUTMSource    = "utm_source"
	ChannelFieldUTMMedium    = "utm_medium"
	ChannelFieldUTMCampaign  = "utm_campaign"
	ChannelFieldReferrerHost = "referrer_host"
	ChannelFieldChannel      = "channel"
)

// CondEndsWith is the channel rule operator for suffixes, e.g. referrer_host ends_with .substack.com.
const CondEndsWith = "ends_with"

// Channel rule limits (the list is one JSON document per org, Postgres 00084).
const (
	MaxChannelRules      = 50
	MaxChannelName       = 64
	MaxChannelConditions = 5
	MaxChannelValue      = 200
)

// ErrInvalidChannelRules wraps every ValidateChannelRules error.
var ErrInvalidChannelRules = errors.New("invalid channel rules")

// ChannelCondition is one test of a channel rule. Matching ignores case.
type ChannelCondition struct {
	Field string `json:"field" enum:"utm_source,utm_medium,utm_campaign,referrer_host,channel" doc:"The visit field: utm_source, utm_medium, utm_campaign, referrer_host or channel (the built-in channel id, e.g. social)." jsonschema:"utm_source, utm_medium, utm_campaign, referrer_host or channel (built-in channel id)."`
	Op    string `json:"op" enum:"eq,neq,contains,starts_with,ends_with" doc:"eq, neq, contains, starts_with or ends_with; case-insensitive." jsonschema:"eq, neq, contains, starts_with or ends_with; case-insensitive."`
	Value string `json:"value" minLength:"1" maxLength:"200" doc:"Value to compare with (1-200 characters)." jsonschema:"Value to compare with."`
}

// ChannelRule names the custom channel of visits that match all its conditions.
type ChannelRule struct {
	Name       string             `json:"name" minLength:"1" maxLength:"64" doc:"Custom channel name, e.g. Influencer." jsonschema:"Custom channel name."`
	Conditions []ChannelCondition `json:"conditions" minItems:"1" maxItems:"5" nullable:"false" doc:"All must match (AND), 1-5." jsonschema:"Conditions, all must match."`
}

// ValidateChannelRules trims names and values in place and checks the list's shape. Errors wrap
// ErrInvalidChannelRules and name the rule (1-based) for the user.
func ValidateChannelRules(rules []ChannelRule) error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidChannelRules, fmt.Sprintf(format, a...))
	}
	if len(rules) > MaxChannelRules {
		return bad("at most %d rules", MaxChannelRules)
	}
	for i := range rules {
		r := &rules[i]
		r.Name = strings.TrimSpace(r.Name)
		if r.Name == "" || utf8.RuneCountInString(r.Name) > MaxChannelName {
			return bad("rule %d: name must be 1-%d characters", i+1, MaxChannelName)
		}
		if len(r.Conditions) == 0 || len(r.Conditions) > MaxChannelConditions {
			return bad("rule %d: 1-%d conditions", i+1, MaxChannelConditions)
		}
		for j := range r.Conditions {
			c := &r.Conditions[j]
			c.Value = strings.TrimSpace(c.Value)
			switch c.Field {
			case ChannelFieldUTMSource, ChannelFieldUTMMedium, ChannelFieldUTMCampaign, ChannelFieldReferrerHost, ChannelFieldChannel:
			default:
				return bad("rule %d, condition %d: field must be utm_source, utm_medium, utm_campaign, referrer_host or channel", i+1, j+1)
			}
			switch c.Op {
			case CondEq, CondNeq, CondContains, CondStartsWith, CondEndsWith:
			default:
				return bad("rule %d, condition %d: op must be eq, neq, contains, starts_with or ends_with", i+1, j+1)
			}
			if c.Value == "" || utf8.RuneCountInString(c.Value) > MaxChannelValue {
				return bad("rule %d, condition %d: value must be 1-%d characters", i+1, j+1, MaxChannelValue)
			}
		}
	}
	return nil
}

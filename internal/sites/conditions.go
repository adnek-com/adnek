package sites

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Prop condition operators.
const (
	CondEq         = "eq"
	CondNeq        = "neq"
	CondContains   = "contains"
	CondStartsWith = "starts_with"
)

// Prop condition limits.
const (
	MaxConditions     = 5
	MaxConditionValue = 512
)

// PropCondition restricts an event goal or an event funnel step to events whose custom property matches. Conditions
// are evaluated at query time like the goal itself, so they apply to all stored history.
type PropCondition struct {
	Key   string `json:"key" pattern:"^[A-Za-z0-9_.-]{1,64}$" doc:"Custom property key, e.g. plan (letters, digits, _ . -, max 64)." jsonschema:"Custom property key, e.g. plan."`
	Op    string `json:"op" enum:"eq,neq,contains,starts_with" doc:"eq, neq (also true for events without the property), contains or starts_with; case-sensitive." jsonschema:"eq, neq (also true for events without the property), contains or starts_with; case-sensitive."`
	Value string `json:"value" minLength:"1" maxLength:"512" doc:"Value to compare with (1-512 characters)." jsonschema:"Value to compare with (1-512 characters)."`
}

// Matches reports whether props satisfies c (a missing property reads as "", as in ClickHouse).
func (c PropCondition) Matches(props map[string]string) bool {
	v := props[c.Key]
	switch c.Op {
	case CondEq:
		return v == c.Value
	case CondNeq:
		return v != c.Value
	case CondContains:
		return strings.Contains(v, c.Value)
	case CondStartsWith:
		return strings.HasPrefix(v, c.Value)
	}
	return false
}

// ConditionsMatch reports whether props satisfies every condition (AND).
func ConditionsMatch(cs []PropCondition, props map[string]string) bool {
	for _, c := range cs {
		if !c.Matches(props) {
			return false
		}
	}
	return true
}

// validateConditions trims values in place and checks count, keys, ops and values; the error text is user-facing.
func validateConditions(cs []PropCondition) error {
	if len(cs) > MaxConditions {
		return fmt.Errorf("at most %d property conditions", MaxConditions)
	}
	for i := range cs {
		c := &cs[i]
		c.Key = strings.TrimSpace(c.Key)
		if !PropKeyRe.MatchString(c.Key) {
			return fmt.Errorf("condition %d: key must be 1-64 letters, digits, _ . or -", i+1)
		}
		switch c.Op {
		case CondEq, CondNeq, CondContains, CondStartsWith:
		default:
			return fmt.Errorf("condition %d: op must be eq, neq, contains or starts_with", i+1)
		}
		if c.Value == "" || utf8.RuneCountInString(c.Value) > MaxConditionValue {
			return fmt.Errorf("condition %d: value must be 1-%d characters", i+1, MaxConditionValue)
		}
	}
	return nil
}

// MatchPathMatches converts on a pageview whose path matches a pattern: * stands for any characters (also /),
// everything else is literal, e.g. /blog/*/comments.
const MatchPathMatches = "path_matches"

// LikePattern turns a path pattern into a ClickHouse LIKE pattern: % and _ are escaped, * becomes %.
func LikePattern(pattern string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`, `*`, `%`)
	return r.Replace(pattern)
}

// PathMatches reports whether path matches pattern (see MatchPathMatches); the Go twin of LikePattern.
func PathMatches(pattern, path string) bool {
	re := "^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$"
	ok, _ := regexp.MatchString(re, path)
	return ok
}

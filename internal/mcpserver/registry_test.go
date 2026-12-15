package mcpserver

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
)

// TestRegistry: every tool the server registers has a complete registry entry, every entry registers (with all
// dependencies), and tools/list carries the registry's annotations.
func TestRegistry(t *testing.T) {
	classes := []DataClass{ClassAggregate, ClassVisitor, ClassCommerce, ClassErrorText}
	toolsets := []Toolset{ToolsetReporting, ToolsetState, ToolsetConfig, ToolsetTracking, ToolsetInsights, ToolsetAgent}
	if len(specs) != len(registry) {
		t.Fatalf("%d registry entries but %d names: duplicate tool name", len(registry), len(specs))
	}
	for _, s := range registry {
		if s.Title == "" || s.Description == "" || s.bind.add == nil {
			t.Errorf("%s: title, description or handler missing", s.Name)
		}
		if _, err := authz.ParseScopes([]string{string(s.Perm)}); s.Perm == "" || err != nil {
			t.Errorf("%s: permission %q is not a known scope", s.Name, s.Perm)
		}
		if !slices.Contains(classes, s.Class) || !slices.Contains(toolsets, s.Toolset) || s.Tier < T0 || s.Tier > T3 || s.Phase == "" {
			t.Errorf("%s: class %q, toolset %q, tier %d, phase %q", s.Name, s.Class, s.Toolset, s.Tier, s.Phase)
		}
		if s.EmbedOK && (s.write() || s.Class != ClassAggregate) || s.Annotations.ReadOnlyHint && s.Tier != T0 || s.Tier == T3 { // embed: aggregate reads only (embed_test.go); reads run directly
			t.Errorf("%s: tier %d, embed %v", s.Name, s.Tier, s.EmbedOK)
		}
		// Every write tool goes through the write machinery (bindWrite: dispatch, tiers, dry_run, client_ref); propose
		// files its changes through it.
		if wantPlan := s.write() && s.Name != "propose"; (s.bind.plan != nil) != wantPlan {
			t.Errorf("%s: write tool without the write machinery (or a read tool with it)", s.Name)
		}
		a := s.Annotations
		// Only alerts, scheduled reports and webhooks reach outside this adnek instance, and only after a person's approval
		// (concept §3 principle 4), and invite_member, whose email adnek sends after an approval: open world means tier T2
		// with alerts:write or members:invite, or a tool whose changes may be such
		// (apply_config_plan's steps, propose's changes); the annotations are static, so those say open world too.
		outbound := s.Tier == T2 && (s.Perm == authz.AlertsWrite || s.Perm == authz.MembersInvite) && s.write()
		carries := s.Name == "apply_config_plan" || s.Name == "propose"
		if a.OpenWorldHint == nil || *a.OpenWorldHint && !outbound && !carries || carries && !*a.OpenWorldHint {
			t.Errorf("%s: openWorldHint %v with tier %d and %s", s.Name, a.OpenWorldHint != nil && *a.OpenWorldHint, s.Tier, s.Perm)
		}
		if carries && !planTool(specs["save_alert"]) {
			t.Error("save_alert is no longer a plan step: apply_config_plan need not say open world")
		}
		if a.ReadOnlyHint && (!a.IdempotentHint || a.DestructiveHint != nil) {
			t.Errorf("%s: a read tool is idempotent and has no destructiveHint", s.Name)
		}
		if !a.ReadOnlyHint && a.DestructiveHint == nil { // the default is true: say it
			t.Errorf("%s: a write tool sets destructiveHint", s.Name)
		}
		if a.ReadOnlyHint && len(s.Redact) > 0 {
			t.Errorf("%s: only write arguments are logged, Redact is unused", s.Name)
		}
		var args []string
		for i := range s.bind.in.NumField() {
			name, _, _ := strings.Cut(s.bind.in.Field(i).Tag.Get("json"), ",")
			args = append(args, name)
		}
		for _, k := range s.Redact {
			if !slices.Contains(args, k) {
				t.Errorf("%s: Redact names %q, not an argument of %v", s.Name, k, args)
			}
		}
		if s.Offered != nil && !s.Offered(fullOptions()) {
			t.Errorf("%s: not offered with every dependency set", s.Name)
		}
	}

	listed := listTools(t, fullOptions())
	if len(listed) != len(registry) {
		t.Errorf("%d tools registered, %d in the registry", len(listed), len(registry))
	}
	for _, tool := range listed {
		s := specs[tool.Name]
		if s == nil {
			t.Errorf("%s: registered without a registry entry", tool.Name)
			continue
		}
		if tool.Annotations == nil || !reflect.DeepEqual(*tool.Annotations, s.Annotations) {
			t.Errorf("%s: annotations %+v, registry %+v", tool.Name, tool.Annotations, s.Annotations)
		}
	}
}

// TestUntrustedMarked: every string in a tool's result is either marked untrusted or declared trusted, so a new field
// with visitor-sent text cannot reach a model unmarked; stale entries fail too. Values of type any (query rows) are
// listed by their field: query marks its string columns per call.
func TestUntrustedMarked(t *testing.T) {
	for _, s := range registry {
		var paths []string
		stringPaths(s.bind.out, "", map[reflect.Type]bool{}, &paths)
		for _, p := range paths {
			if !covers(s.Untrusted, p) && !covers(s.Trusted, p) {
				t.Errorf("%s: string %q is neither Untrusted nor Trusted", s.Name, p)
			}
		}
		for _, e := range append(slices.Clone(s.Untrusted), s.Trusted...) {
			if !slices.ContainsFunc(paths, func(p string) bool { return covers([]string{e}, p) }) {
				t.Errorf("%s: %q matches no string of the result", s.Name, e)
			}
		}
	}
}

// stringPaths lists the dotted JSON paths of the string values in a result of type t (lists are transparent).
// Values of interface type (any) and maps with string keys are listed too: they may hold visitor text.
func stringPaths(t reflect.Type, prefix string, seen map[reflect.Type]bool, out *[]string) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String, reflect.Interface:
		*out = append(*out, prefix)
	case reflect.Map:
		*out = append(*out, prefix)
		stringPaths(t.Elem(), prefix, seen, out)
	case reflect.Struct:
		if t.PkgPath() == "time" || seen[t] {
			return
		}
		seen[t] = true
		defer delete(seen, t)
		for i := range t.NumField() {
			f := t.Field(i)
			name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
			if !f.IsExported() || name == "-" || strings.Contains(opts, "string") {
				continue
			}
			if f.Anonymous && name == "" {
				stringPaths(f.Type, prefix, seen, out)
				continue
			}
			if name == "" {
				name = f.Name
			}
			p := name
			if prefix != "" {
				p = prefix + "." + name
			}
			stringPaths(f.Type, p, seen, out)
		}
	}
}

// TestCustomDimensionsGated (bug 4): list_custom_dimensions has a permission like every tool, so a role without
// stats:read does not see it and an OAuth token without the scope gets the insufficient_scope step-up.
func TestCustomDimensionsGated(t *testing.T) {
	srv := httptest.NewServer(Handler(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1}}}, Engine: &fakeEngine{},
		Auth: auth.New(oauthVerifier{}, nil), OAuth: challenger{}, Dimensions: struct{ DimensionStore }{}}))
	t.Cleanup(srv.Close)
	if tl, err := connect(t, srv.URL, "member").ListTools(t.Context(), nil); err != nil || len(tl.Tools) != 2 { // get_access, get_org_state
		t.Errorf("member without stats:read lists %v (%v)", tl, err)
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_custom_dimensions","arguments":{"site_id":1}}}`))
	req.Header.Set("Authorization", "Bearer sites-only")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	ch, _ := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	if resp.StatusCode != http.StatusForbidden || len(ch) != 1 || ch[0].Params["scope"] != "stats:read" {
		t.Errorf("list_custom_dimensions with sites:read = %d %+v", resp.StatusCode, ch)
	}
}

// TestVisitorToolsListed: visits:read tools are listed for an org role when one website has the visitor log on (the
// org itself has no visitor log), and not when none has.
func TestVisitorToolsListed(t *testing.T) {
	for _, logOn := range []bool{true, false} {
		srv := httptest.NewServer(Handler(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1}, {ID: 2, OrgID: 1, VisitorLogEnabled: logOn}}},
			Engine: &fakeEngine{}, Auth: auth.New(policyVerifier{}, nil), Visits: struct{ api.VisitLog }{},
			Recordings: struct{ RecordingLister }{}}))
		t.Cleanup(srv.Close)
		tl, err := connect(t, srv.URL, "sat-visits").ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"get_visit", "get_visitor_profile", "list_recordings", "list_visits"}
		var got []string
		for _, tool := range tl.Tools {
			if slices.Contains(want, tool.Name) {
				got = append(got, tool.Name)
			}
		}
		if !logOn {
			want = nil
		}
		if !slices.Equal(got, want) {
			t.Errorf("visitor log %v: tools %v, want %v", logOn, got, want)
		}
	}
}

// TestUntrustedCleaned: bind cleans every string at an Untrusted path of every tool's result (control, bidi and
// zero-width characters removed), whatever its handler did, and leaves the trusted strings alone.
func TestUntrustedCleaned(t *testing.T) {
	const dirty, cleaned = "a\u202eb\x00c\u200b", "abc"
	for _, s := range registry {
		if s.Untrusted == nil {
			continue // query cleans and marks its own columns (TestQueryUntrusted)
		}
		v := reflect.New(s.bind.out)
		fillStrings(v.Elem(), dirty, 0)
		cleanUntrusted(v.Interface(), s.Untrusted)
		seen := 0
		eachString(v.Elem(), "", func(path, got string) {
			switch {
			case covers(s.Untrusted, path):
				seen++
				if got != cleaned {
					t.Errorf("%s: untrusted %q not cleaned: %q", s.Name, path, got)
				}
			case got != dirty:
				t.Errorf("%s: trusted %q changed: %q", s.Name, path, got)
			}
		})
		if seen == 0 {
			t.Errorf("%s: no untrusted string reached", s.Name)
		}
	}
}

// fillStrings sets every string reachable in v to s: one element per list and map, every pointer allocated.
func fillStrings(v reflect.Value, s string, depth int) {
	if depth > 10 {
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(s)
	case reflect.Interface:
		v.Set(reflect.ValueOf(s))
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fillStrings(v.Elem(), s, depth+1)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillStrings(v.Index(0), s, depth+1)
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String {
			return
		}
		e := reflect.New(v.Type().Elem()).Elem()
		fillStrings(e, s, depth+1)
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(reflect.ValueOf("k").Convert(v.Type().Key()), e)
	case reflect.Struct:
		if v.Type().PkgPath() == "time" {
			return
		}
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				fillStrings(v.Field(i), s, depth+1)
			}
		}
	}
}

// eachString calls f with the dotted JSON path and value of every string in v (as cleanValue walks it).
func eachString(v reflect.Value, path string, f func(path, s string)) {
	switch v.Kind() {
	case reflect.String:
		f(path, v.String())
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			eachString(v.Elem(), path, f)
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			eachString(v.Index(i), path, f)
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			eachString(it.Value(), path, f)
		}
	case reflect.Struct:
		if v.Type().PkgPath() == "time" {
			return
		}
		for i := range v.NumField() {
			fd := v.Type().Field(i)
			name, _, _ := strings.Cut(fd.Tag.Get("json"), ",")
			if !fd.IsExported() || name == "-" {
				continue
			}
			p := path
			if !fd.Anonymous || name != "" {
				if name == "" {
					name = fd.Name
				}
				p = strings.TrimPrefix(path+"."+name, ".")
			}
			eachString(v.Field(i), p, f)
		}
	}
}

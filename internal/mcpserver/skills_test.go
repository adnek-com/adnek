package mcpserver

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/skills"
)

// TestSkillFiles: the repository's skill folders are valid Agent Skills: a SKILL.md with flat frontmatter, a name that
// matches the folder (lowercase letters, digits and hyphens) and a description; at least the three workflows.
func TestSkillFiles(t *testing.T) {
	paths, _ := fs.Glob(skills.FS, "*/SKILL.md")
	names := map[string]bool{}
	for _, p := range paths {
		b, _ := fs.ReadFile(skills.FS, p)
		dir := path.Dir(p)
		fm := frontmatter(b)
		if !strings.HasPrefix(string(b), "---\n") || len(fm) != 2 || fm["name"] != dir ||
			!regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`).MatchString(dir) {
			t.Errorf("%s: frontmatter %v", p, fm)
		}
		if d, _ := fm["description"].(string); len(d) < 50 || len(d) > 1024 {
			t.Errorf("%s: description of %d characters", p, len(d))
		}
		names[dir] = true
	}
	for _, want := range []string{"integrate-adnek", "weekly-review", "investigate-drop"} {
		if !names[want] {
			t.Errorf("skill %s missing", want)
		}
	}
}

func skillsRPCCall(t *testing.T, url, tok string, body string) map[string]any {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&m) != nil {
		return map[string]any{"status": resp.StatusCode}
	}
	return m
}

// TestSkillsServed: /mcp declares the Skills extension, lists the skills with manifests whose digests and sizes match
// the bytes resources/read serves, gets one by URI, refuses unknown URIs with -32602 and requires a token.
func TestSkillsServed(t *testing.T) {
	srv := httptest.NewServer(Handler(resourceOptions(&auditSink{})))
	t.Cleanup(srv.Close)

	cs := connect(t, srv.URL, "admin")
	if caps := cs.InitializeResult().Capabilities; caps.Extensions[skillsExtension] == nil || caps.Resources == nil ||
		!caps.Resources.Subscribe || caps.Tools.ListChanged {
		t.Errorf("capabilities %+v", caps)
	}

	list := skillsRPCCall(t, srv.URL, "admin", `{"jsonrpc":"2.0","id":1,"method":"skills/list","params":{}}`)
	res, _ := list["result"].(map[string]any)
	entries, _ := res["skills"].([]any)
	if len(entries) < 3 || res["resultType"] != "complete" || res["ttlMs"] == nil || res["cacheScope"] == nil {
		t.Fatalf("skills/list: %v", list)
	}
	for _, e := range entries {
		e := e.(map[string]any)
		uri := e["uri"].(string)
		rr, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
		if err != nil {
			t.Fatalf("read %s: %v", uri, err)
		}
		text := rr.Contents[0].Text
		sum := sha256.Sum256([]byte(text))
		file := e["resources"].([]any)[0].(map[string]any)
		if file["digest"] != "sha256:"+hex.EncodeToString(sum[:]) || int(file["size"].(float64)) != len(text) ||
			e["frontmatter"].(map[string]any)["name"] == nil || rr.Contents[0].MIMEType != "text/markdown" {
			t.Errorf("%s: manifest %v does not match the served file", uri, file)
		}
	}
	got := skillsRPCCall(t, srv.URL, "admin", `{"jsonrpc":"2.0","id":2,"method":"skills/get","params":{"uri":"skill://weekly-review/SKILL.md"}}`)
	if r, _ := got["result"].(map[string]any); r == nil || r["skill"].(map[string]any)["uri"] != "skill://weekly-review/SKILL.md" {
		t.Errorf("skills/get: %v", got)
	}
	got = skillsRPCCall(t, srv.URL, "admin", `{"jsonrpc":"2.0","id":3,"method":"skills/get","params":{"uri":"skill://nope/SKILL.md"}}`)
	if e, _ := got["error"].(map[string]any); e == nil || e["code"] != float64(-32602) {
		t.Errorf("unknown skill: %v", got)
	}
	if got := skillsRPCCall(t, srv.URL, "nope", `{"jsonrpc":"2.0","id":4,"method":"skills/list","params":{}}`); got["status"] != http.StatusUnauthorized {
		t.Errorf("without a valid token: %v", got)
	}
}

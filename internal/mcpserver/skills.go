package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/skills"
)

// Skills over MCP (concept §7 "Ressourcen, Prompts, Skills", P4; extension io.modelcontextprotocol/skills, Beta): the
// skill folders of the repository's skills/ directory, served on /mcp and /mcp/readonly. skills/list and skills/get
// are answered here at the HTTP layer, before the SDK (go-sdk v1.9.1 routes no extension methods); the files are
// resources skill://<name>/<file> read through resources/read. stdio declares no extension (the SDK there cannot
// answer the methods): local agents load the same folders from disk.

const skillsExtension = "io.modelcontextprotocol/skills"

// skillsTTL is the ttlMs of the skill results: the files change only with a release.
const skillsTTL = time.Hour

// SkillEntry is one skill as skills/list and skills/get return it.
type SkillEntry struct {
	URI         string          `json:"uri"`
	Frontmatter map[string]any  `json:"frontmatter"`
	Resources   []SkillResource `json:"resources"`
}

// SkillResource is one file of a skill's manifest.
type SkillResource struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Size   int    `json:"size"`
}

// skillEntries and skillFiles are built once from skills.FS.
var skillEntries, skillFiles = loadSkills(skills.FS)

func loadSkills(fsys fs.FS) ([]SkillEntry, map[string][]byte) {
	files := map[string][]byte{}
	var entries []SkillEntry
	paths, _ := fs.Glob(fsys, "*/SKILL.md")
	for _, p := range paths {
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			panic(err)
		}
		uri := "skill://" + p
		sum := sha256.Sum256(b)
		files[uri] = b
		entries = append(entries, SkillEntry{URI: uri, Frontmatter: frontmatter(b),
			Resources: []SkillResource{{URI: uri, Digest: "sha256:" + hex.EncodeToString(sum[:]), Size: len(b)}}})
	}
	return entries, files
}

// frontmatter reads the YAML frontmatter of a SKILL.md. ponytail: flat "key: value" lines only, as adnek's skills
// use (TestSkillFiles checks it); a YAML parser when a skill needs lists or nesting.
func frontmatter(b []byte) map[string]any {
	out := map[string]any{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	if !sc.Scan() || sc.Text() != "---" {
		return out
	}
	for sc.Scan() && sc.Text() != "---" {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

// addSkills registers every skill file as a resource (resources/read; filterResources leaves them out of
// resources/list, skills/list lists them).
func addSkills(srv *mcp.Server) {
	for uri := range skillFiles {
		srv.AddResource(&mcp.Resource{URI: uri, Name: path.Base(path.Dir(strings.TrimPrefix(uri, "skill://"))), MIMEType: "text/markdown"},
			func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{Cacheable: mcp.Cacheable{TTLMs: int(skillsTTL.Milliseconds()), CacheScope: "private"},
					Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: "text/markdown", Text: string(skillFiles[req.Params.URI])}}}, nil
			})
	}
}

// skillsRPC answers skills/list and skills/get (one JSON-RPC request per POST, as Streamable HTTP sends them) and
// passes everything else on. It runs behind the bearer-token check and scopeGate.
func skillsRPC(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
		if err != nil || len(body) > 1<<20 {
			http.Error(w, "request body too large or unreadable", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				URI string `json:"uri"`
			} `json:"params"`
		}
		if json.Unmarshal(body, &msg) != nil || (msg.Method != "skills/list" && msg.Method != "skills/get") || len(msg.ID) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		resp := map[string]any{"jsonrpc": "2.0", "id": msg.ID}
		result := map[string]any{"resultType": "complete", "ttlMs": skillsTTL.Milliseconds(), "cacheScope": "private",
			"_meta": map[string]any{"io.modelcontextprotocol/serverInfo": map[string]any{"name": "adnek"}}}
		if msg.Method == "skills/list" {
			result["skills"] = skillEntries
			resp["result"] = result
		} else if e, ok := skillEntry(msg.Params.URI); ok {
			result["skill"] = e
			resp["result"] = result
		} else {
			resp["error"] = map[string]any{"code": -32602, "message": "unknown skill", "data": map[string]any{"uri": msg.Params.URI}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
}

func skillEntry(uri string) (SkillEntry, bool) {
	for _, e := range skillEntries {
		if e.URI == uri {
			return e, true
		}
	}
	return SkillEntry{}, false
}

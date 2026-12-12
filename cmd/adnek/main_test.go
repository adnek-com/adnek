package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRunUsage covers argument handling that must fail before any config or database access.
func TestRunUsage(t *testing.T) {
	tests := []struct {
		args []string
		want error
	}{
		{nil, errUsage},
		{[]string{"nope"}, errUsage},
		{[]string{"help"}, flag.ErrHelp},
		{[]string{"serve", "--bogus"}, errUsage},
		{[]string{"migrate", "extra"}, errUsage},
		{[]string{"token"}, errUsage},
		{[]string{"token", "delete"}, errUsage},
		{[]string{"token", "create", "--name", "x"}, errUsage},
		{[]string{"token", "create", "--org-id", "1"}, errUsage},
		{[]string{"token", "create", "--org-id", "4294967296", "--name", "x"}, errUsage},
		{[]string{"token", "create", "--org-id", "1", "--name", "x", "--scopes", "read:stats,root"}, errUsage},
		{[]string{"bootstrap", "--org", "A", "--site", "B"}, errUsage},
		{[]string{"bootstrap", "--org", " ", "--site", "B", "--domain", "c.com"}, errUsage},
		{[]string{"bootstrap", "--org", "A", "--site", "B", "--domain", "c.com", "--timezone", "Europe/Berln"}, errUsage},
		{[]string{"bootstrap", "--org", "A", "--site", "B", "--domain", "c.com", "--currency", "EURO"}, errUsage},
		{[]string{"bootstrap", "--org", "A", "--site", "B", "--domain", "c.com", "--currency", "XYZ"}, errUsage},
		{[]string{"user", "instance-admin", "--email", "a@b.example"}, errUsage},
		{[]string{"user", "instance-admin", "--email", "a@b.example", "--grant", "--revoke"}, errUsage},
		{[]string{"user", "instance-admin", "--grant"}, errUsage},
	}
	for _, tt := range tests {
		err := run(context.Background(), tt.args, &bytes.Buffer{}, &bytes.Buffer{})
		if !errors.Is(err, tt.want) {
			t.Errorf("run(%q) = %v, want %v", tt.args, err, tt.want)
		}
	}
}

func TestVersionAndOpenAPI(t *testing.T) {
	var out bytes.Buffer
	for _, arg := range []string{"version", "--version", "-v"} {
		out.Reset()
		if err := run(context.Background(), []string{arg}, &out, &out); err != nil || strings.TrimSpace(out.String()) != version {
			t.Fatalf("%s: %q, %v", arg, out.String(), err)
		}
	}

	file := filepath.Join(t.TempDir(), "api", "openapi.json")
	if err := run(context.Background(), []string{"openapi", "--out", file}, &out, &out); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		OpenAPI string         `json:"openapi"`
		Paths   map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.OpenAPI != "3.1.0" || spec.Paths["/api/v1/query"] == nil {
		t.Fatalf("unexpected spec: openapi=%q paths=%d", spec.OpenAPI, len(spec.Paths))
	}
}

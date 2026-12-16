package docs_test

import (
	"os"
	"strings"
	"testing"
)

// TestReaderCopies keeps the row-policy user that the Coolify compose files (both variants) and the Dokploy one carry
// inline (`content: |`) equal to deploy/compose/clickhouse-reader.xml, the copy TestIntegrationRowPolicies checks.
func TestReaderCopies(t *testing.T) {
	want, err := os.ReadFile("../deploy/compose/clickhouse-reader.xml")
	if err != nil {
		t.Fatal(err)
	}
	norm := func(s string) string { return strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n") }
	for file, indent := range map[string]string{
		"../deploy/coolify/docker-compose.yml":                   "          ",
		"../deploy/coolify/docker-compose.external-postgres.yml": "          ",
		"../deploy/dokploy/docker-compose.yml":                   "      ",
	} {
		compose, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		in := false
		for _, line := range strings.Split(strings.ReplaceAll(string(compose), "\r\n", "\n"), "\n") {
			if !in {
				in = strings.HasSuffix(strings.TrimSpace(line), "content: |")
				continue
			}
			if line != "" && !strings.HasPrefix(line, indent) {
				break
			}
			got = append(got, strings.TrimPrefix(line, indent))
		}
		if len(got) == 0 {
			t.Errorf("%s has no `content: |` block for the reader user", file)
			continue
		}
		if norm(strings.Join(got, "\n")) != norm(string(want)) {
			t.Errorf("the reader user in %s differs from deploy/compose/clickhouse-reader.xml: copy the file into the `content` block, indented by %d spaces", file, len(indent))
		}
	}
}

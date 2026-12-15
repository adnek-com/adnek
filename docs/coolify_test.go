package docs_test

import (
	"os"
	"strings"
	"testing"
)

// TestCoolifyReaderCopy keeps the row-policy user that Coolify writes from the compose file's `content` equal to
// deploy/compose/clickhouse-reader.xml, the copy TestIntegrationRowPolicies checks.
func TestCoolifyReaderCopy(t *testing.T) {
	want, err := os.ReadFile("../deploy/compose/clickhouse-reader.xml")
	if err != nil {
		t.Fatal(err)
	}
	compose, err := os.ReadFile("../deploy/coolify/docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	const indent = "          "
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
		t.Fatal("deploy/coolify/docker-compose.yml has no `content: |` block for the reader user")
	}
	norm := func(s string) string { return strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n") }
	if norm(strings.Join(got, "\n")) != norm(string(want)) {
		t.Error("the reader user in deploy/coolify/docker-compose.yml differs from deploy/compose/clickhouse-reader.xml: copy the file into the `content` block, indented by 10 spaces")
	}
}

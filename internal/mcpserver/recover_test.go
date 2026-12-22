package mcpserver

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/semantic"
)

type panicEngine struct{}

func (panicEngine) Run(context.Context, semantic.Scope, semantic.Query) (*semantic.Result, error) {
	panic("boom")
}

// TestPanicRecovered (MCPA-3): a tool that panics answers an internal error instead of ending the process, and the
// server goes on serving.
func TestPanicRecovered(t *testing.T) {
	srv := httptest.NewServer(Handler(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "UTC"}}}, Engine: panicEngine{}, Auth: testAuth}))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "org1")
	args := map[string]any{"site_ids": []int{1}, "from": "2026-03-01", "to": "2026-03-01", "metrics": []string{"visitors"}}
	for range 2 {
		if _, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "query", Arguments: args}); err == nil || !strings.Contains(err.Error(), "internal error") {
			t.Errorf("a panicking query: %v, want an internal error", err)
		}
	}
}

type deadlineEngine struct{ left chan time.Duration }

func (e deadlineEngine) Run(ctx context.Context, _ semantic.Scope, _ semantic.Query) (*semantic.Result, error) {
	d, ok := ctx.Deadline()
	if !ok {
		e.left <- 0
	} else {
		e.left <- time.Until(d)
	}
	return &semantic.Result{}, nil
}

// TestCallDeadline (MCPA-8): a tool call as a whole has a deadline, so a call nobody waits for frees the org's query
// slots.
func TestCallDeadline(t *testing.T) {
	eng := deadlineEngine{left: make(chan time.Duration, 1)}
	srv := httptest.NewServer(Handler(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "UTC"}}}, Engine: eng, Auth: testAuth}))
	t.Cleanup(srv.Close)
	call(t, connect(t, srv.URL, "org1"), "query", map[string]any{"site_ids": []int{1}, "from": "2026-03-01", "to": "2026-03-01", "metrics": []string{"visitors"}})
	if left := <-eng.left; left <= 0 || left > callTimeout {
		t.Errorf("the query's context ends in %v, want within %v", left, callTimeout)
	}
}

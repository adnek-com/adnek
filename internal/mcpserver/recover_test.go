package mcpserver

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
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

// TestSubscribeNotAdvertised (MCPA-9): clients before 2026-07-28 (initialize) are not offered resources.subscribe,
// which adnek refuses; the refusal and other plain errors carry JSON-RPC codes, not 0.
func TestSubscribeNotAdvertised(t *testing.T) {
	srv := httptest.NewServer(Handler(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "UTC"}}}, Engine: &fakeEngine{}, Auth: testAuth}))
	t.Cleanup(srv.Close)
	post := func(body string) map[string]any {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer org1")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Mcp-Protocol-Version", "2025-06-18")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		_, data, _ := strings.Cut(string(b), "data: ")
		m := map[string]any{}
		if err := json.Unmarshal([]byte(cmp.Or(data, string(b))), &m); err != nil {
			t.Fatalf("%s: %v", b, err)
		}
		return m
	}
	m := post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	res, _ := m["result"].(map[string]any)
	caps, _ := res["capabilities"].(map[string]any)
	if r, ok := caps["resources"].(map[string]any); !ok || r["subscribe"] == true {
		t.Errorf("initialize 2025-06-18: resources %v, want them without subscribe", caps["resources"])
	}
	m = post(`{"jsonrpc":"2.0","id":2,"method":"resources/subscribe","params":{"uri":"adnek://catalog"}}`)
	if e, _ := m["error"].(map[string]any); e == nil || e["code"] != float64(jsonrpc.CodeMethodNotFound) {
		t.Errorf("resources/subscribe: %v, want code %d", m, jsonrpc.CodeMethodNotFound)
	}
}

func TestRPCError(t *testing.T) {
	for err, want := range map[error]int64{
		deniedError("not allowed"):                    jsonrpc.CodeInvalidParams,
		fmt.Errorf("%w: x", semantic.ErrInvalidQuery): jsonrpc.CodeInvalidParams,
		errUnauthenticated:                            jsonrpc.CodeInvalidRequest,
		ErrStdioToken:                                 jsonrpc.CodeInvalidRequest,
		errors.New("could not check site access"):     jsonrpc.CodeInternalError,
		&jsonrpc.Error{Code: -32002, Message: "nf"}:   -32002,
	} {
		var w *jsonrpc.Error
		if !errors.As(rpcError(err), &w) || w.Code != want || w.Message != err.Error() {
			t.Errorf("%v: %v, want code %d", err, rpcError(err), want)
		}
	}
}

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// The dispatch adapter (MCP concept §4.2): MCP write tools, and approved MCP changes, run the /api/v1 handlers in
// this process, so every permission check, hidden handler check and REST audit entry applies to them unchanged. The
// principal travels under dispatchKey, an unexported context key: nothing outside this package can set it, and an
// HTTP request has no way to put a value on its context, so the auth middleware skips authentication only for calls
// made through Dispatch (TestDispatchKeyNotSettable).

type dispatchKey struct{}

type dispatched struct {
	p      authz.Principal
	client iam.Client
}

// Dispatched is the result of one dispatched call.
type Dispatched struct {
	Status int
	Body   json.RawMessage // the response body (JSON, or a problem); empty for 204
}

// OK reports a 2xx status.
func (d Dispatched) OK() bool { return d.Status >= 200 && d.Status < 300 }

// Problem is the detail of an error response, for a tool error the model can act on.
func (d Dispatched) Problem() string {
	var p struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
		Errors []struct {
			Message  string `json:"message"`
			Location string `json:"location"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(d.Body, &p)
	msg := p.Detail
	if msg == "" {
		msg = p.Title
	}
	for _, e := range p.Errors {
		msg += "; " + strings.TrimPrefix(e.Location, "body.") + ": " + e.Message
	}
	if msg == "" {
		msg = http.StatusText(d.Status)
	}
	return msg
}

// Dispatch runs one /api/v1 request on h (a mux the API is registered on) as p, without HTTP and without a
// credential: the principal is p as it is (Via, restrictions, Agent). client is recorded in the REST audit entries.
// body is marshalled to JSON unless it is already a json.RawMessage; nil sends no body.
func Dispatch(ctx context.Context, h http.Handler, p authz.Principal, client iam.Client, method, path string, body any) (Dispatched, error) {
	var raw []byte
	switch b := body.(type) {
	case nil:
	case json.RawMessage:
		raw = b
	default:
		var err error
		if raw, err = json.Marshal(b); err != nil {
			return Dispatched{}, err
		}
	}
	ctx = context.WithValue(ctx, dispatchKey{}, dispatched{p: p, client: client})
	r, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(raw))
	if err != nil {
		return Dispatched{}, err
	}
	r.Header.Set("Accept", "application/json")
	if raw != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if !strings.HasPrefix(r.URL.Path, "/api/v1/") {
		return Dispatched{Status: http.StatusNotFound}, nil // only the REST API, never the UI or /mcp
	}
	w := &recorder{header: http.Header{}, status: http.StatusOK}
	h.ServeHTTP(w, r)
	return Dispatched{Status: w.status, Body: bytes.TrimSpace(w.body.Bytes())}, nil
}

// recorder is the ResponseWriter of a dispatched call.
type recorder struct {
	header http.Header
	body   bytes.Buffer
	status int
	wrote  bool
}

func (w *recorder) Header() http.Header { return w.header }

func (w *recorder) Write(b []byte) (int, error) {
	w.wrote = true
	return w.body.Write(b)
}

func (w *recorder) WriteHeader(code int) {
	if !w.wrote {
		w.status, w.wrote = code, true
	}
}

// dispatchedPrincipal returns the principal of a Dispatch call.
func dispatchedPrincipal(ctx context.Context) (dispatched, bool) {
	d, ok := ctx.Value(dispatchKey{}).(dispatched)
	return d, ok
}

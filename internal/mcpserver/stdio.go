package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strconv"
	"strings"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// stdio mode (`adnek mcp --stdio`, user-management §7.10): the server runs in the client's process tree with the
// normal database configuration, but having database access makes no one a superuser. The caller is the API token
// in ADNEK_TOKEN (personal or service token), verified on every request like a bearer token on /mcp, so its scopes,
// role, site restriction, org policies, expiry, revocation and audit apply unchanged.

// ErrStdioToken is returned when the stdio token is missing or invalid.
var ErrStdioToken = errors.New("ADNEK_TOKEN must be a valid personal or service token (adkp_… or adks_…)")

// ServeStdio serves the MCP tools on transport t for token until the client disconnects or ctx ends.
func ServeStdio(ctx context.Context, o Options, token string, t mcp.Transport) error {
	auth := stdioAuth(o, token)
	if _, err := auth(ctx); err != nil { // fail at start, not on the first call
		return err
	}
	srv := newServer(o, false)
	// Outermost (before filterTools, scopeTenant): every request is authenticated again and carries the principal as
	// a bearer token's would over HTTP, whatever its method (tasks/get and tasks/cancel included). Notifications carry
	// no principal and answer nothing.
	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if strings.HasPrefix(method, "notifications/") {
				return next(ctx, method, req)
			}
			ti, err := auth(ctx)
			if err != nil {
				return nil, rpcError(err)
			}
			setExtra(req, &mcp.RequestExtra{TokenInfo: ti})
			return next(ctx, method, req)
		}
	})
	return srv.Run(ctx, t)
}

// setExtra sets req's Extra. Every request a server receives is an mcp.ServerRequest[P], standard or custom, with the
// same Extra field; P differs, so it is set by reflection.
func setExtra(req mcp.Request, e *mcp.RequestExtra) {
	v := reflect.ValueOf(req)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return
	}
	if f := v.Elem().FieldByName("Extra"); f.CanSet() && f.Type() == reflect.TypeOf(e) {
		f.Set(reflect.ValueOf(e))
	}
}

// stdioAuth verifies token with the token verifier (OAuth access tokens are bound to /mcp over HTTP and not accepted).
// Refusals of a suspended agent and of an org with MCP off are audited as on /mcp (auditRefused).
func stdioAuth(o Options, token string) func(context.Context) (*mcpauth.TokenInfo, error) {
	return func(ctx context.Context) (*mcpauth.TokenInfo, error) {
		if o.Auth == nil || token == "" {
			return nil, ErrStdioToken
		}
		p, err := o.Auth.Verifier.VerifyToken(ctx, token)
		// The org's MCP policy applies (authz.Decide); the audit names the stdio credential, what belongs to the token
		// is keyed by its own type (credType).
		p.Via, p.Cred.Type, p.Cred.TokenType = authz.ViaMCP, authz.CredStdio, p.Cred.Type
		p = principalWithRequest(ctx, p) // a new request id per call
		switch {
		case errors.Is(err, iam.ErrAgentUnsupervised): // a valid token of a suspended agent: say so, as /mcp does
			tools{o: o}.auditRefused(ctx, p, reasonUnsupervised)
			return nil, ErrAgentUnsupervised
		case errors.Is(err, iam.ErrUnauthenticated):
			return nil, ErrStdioToken
		case err != nil:
			slog.ErrorContext(ctx, "token lookup failed", "err", err)
			return nil, errors.New("token lookup failed")
		case !p.Policies[p.OrgID].MCPEnabled:
			tools{o: o}.auditRefused(ctx, p, reasonMCPOff)
			return nil, errMCPOff
		}
		reauth := func(ctx context.Context) (authz.Principal, error) { // subscriptions/listen streams (subscriptions.go)
			ti, err := stdioAuth(o, token)(ctx)
			if err != nil {
				return authz.Principal{}, err
			}
			q, _ := tokenPrincipal(ti)
			return q, nil
		}
		return &mcpauth.TokenInfo{UserID: strconv.FormatInt(p.Cred.ID, 10), Extra: map[string]any{principalKey: p, reauthKey: reauth}}, nil
	}
}

package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"strconv"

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
	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler { // outermost: before filterTools, scopeTenant
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			var extra **mcp.RequestExtra
			switch r := req.(type) { // the methods that read the principal
			case *mcp.CallToolRequest:
				extra = &r.Extra
			case *mcp.ListToolsRequest:
				extra = &r.Extra
			case *mcp.ReadResourceRequest:
				extra = &r.Extra
			case *mcp.ListResourcesRequest:
				extra = &r.Extra
			case *mcp.ListResourceTemplatesRequest:
				extra = &r.Extra
			case *mcp.SubscriptionsListenRequest:
				extra = &r.Extra
			}
			if extra != nil {
				ti, err := auth(ctx)
				if err != nil {
					return nil, err
				}
				*extra = &mcp.RequestExtra{TokenInfo: ti}
			}
			return next(ctx, method, req)
		}
	})
	return srv.Run(ctx, t)
}

// stdioAuth verifies token with the token verifier (OAuth access tokens are bound to /mcp over HTTP and not accepted).
func stdioAuth(o Options, token string) func(context.Context) (*mcpauth.TokenInfo, error) {
	return func(ctx context.Context) (*mcpauth.TokenInfo, error) {
		if o.Auth == nil || token == "" {
			return nil, ErrStdioToken
		}
		p, err := o.Auth.Verifier.VerifyToken(ctx, token)
		switch {
		case errors.Is(err, iam.ErrAgentUnsupervised): // a valid token of a suspended agent: say so, as /mcp does
			return nil, ErrAgentUnsupervised
		case errors.Is(err, iam.ErrUnauthenticated):
			return nil, ErrStdioToken
		case err != nil:
			slog.ErrorContext(ctx, "token lookup failed", "err", err)
			return nil, errors.New("token lookup failed")
		case !p.Policies[p.OrgID].MCPEnabled:
			return nil, errMCPOff
		}
		// The org's MCP policy applies (authz.Decide); the audit names the stdio credential.
		p.Via, p.Cred.Type = authz.ViaMCP, authz.CredStdio
		reauth := func(ctx context.Context) (authz.Principal, error) { // subscriptions/listen streams (subscriptions.go)
			ti, err := stdioAuth(o, token)(ctx)
			if err != nil {
				return authz.Principal{}, err
			}
			q, _ := tokenPrincipal(ti)
			return q, nil
		}
		return &mcpauth.TokenInfo{UserID: strconv.FormatInt(p.Cred.ID, 10), Extra: map[string]any{principalKey: principalWithRequest(ctx, p), reauthKey: reauth}}, nil // a new request id per call
	}
}

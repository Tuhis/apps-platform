package publisher

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
)

// What someone may do here is asked at each request (docs/01-roles.md, "Where
// it is checked"). Which apps are theirs is a second question, for ownApp.

var errCantAsk = &userError{status: http.StatusServiceUnavailable, text: "access can't be checked right now. Try again in a few minutes"}

// may returns nil if the user may do that. Any other answer than a clear yes is
// a refusal. what is for the log.
func (p *Publisher) may(ctx context.Context, u User, q access.Question, what string) error {
	ok, err := p.access.May(ctx, u.ID, q)
	if err != nil {
		return errCantAsk // the access package logs why
	}
	if ok {
		return nil
	}
	p.log.Info("refused", "user", u.ID, "name", u.Name, "question", string(q), "what", what)
	// Which of the two it is, only to explain it.
	if q == access.Publish {
		viewer, err := p.access.May(ctx, u.ID, access.OpenApps)
		if err != nil {
			return errCantAsk
		}
		if viewer {
			return &userError{status: http.StatusForbidden, viewer: true,
				text: fmt.Sprintf("you are signed in as %s, who can open apps here but not publish them. Ask the operator to make you a creator", u.Name)}
		}
	}
	return &userError{status: http.StatusForbidden,
		text: fmt.Sprintf("you are signed in as %s, but you haven't been given access yet. Ask the person who invited you", u.Name)}
}

// onlyCreators refuses every method, not only the tools. It is a JSON-RPC error
// with HTTP status 200: after a 403, Claude Code asks the person to sign in
// again, which can't help, and hides the reason (D10).
func (p *Publisher) onlyCreators(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		var u User
		ok := false
		if extra := req.GetExtra(); extra != nil {
			u, ok = userFrom(extra.Header)
		}
		if !ok {
			return nil, &jsonrpc.Error{Code: refusedCode, Message: "not signed in"}
		}
		if err := p.may(ctx, u, access.Publish, method); err != nil {
			text := err.Error()
			var told *userError
			if errors.As(err, &told) && told.status == http.StatusForbidden {
				text += ", then reconnect"
			}
			return nil, &jsonrpc.Error{Code: refusedCode, Message: capital(text) + ". Signing in again doesn't help."}
		}
		if err := p.agentSeen(ctx, u); err != nil { // which is no reason to refuse it
			p.log.Error("noting an agent", "user", u.ID, "err", err)
		}
		return next(ctx, method, req)
	}
}

const refusedCode = -32001 // from the range that JSON-RPC leaves to servers

func capital(s string) string {
	if s != "" && s[0] >= 'a' && s[0] <= 'z' {
		return string(s[0]-'a'+'A') + s[1:]
	}
	return s
}

// Ready says whether this copy knows how to ask who may do what. Until then it
// refuses everyone.
func (p *Publisher) Ready() bool { return p.access.Ready() }

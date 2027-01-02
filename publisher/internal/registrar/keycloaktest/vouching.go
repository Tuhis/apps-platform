package keycloaktest

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

// How the login trusts the registrar for somebody new, and its locks
// (docs/24-joining-without-a-one-time-password.md, "The login's settings"). The
// private side sets up the same.

const (
	// VouchSecret is what the login shows when it redeems a code.
	VouchSecret = "test-secret-of-the-login"
	// VouchIssuer is the registrar's name in the login's settings.
	VouchIssuer = "http://localhost:8199"
	// JoinClient is the client for the way to the login, and JoinReturn where it
	// leads back to.
	JoinClient = "join"
	JoinReturn = "http://localhost:8199/joining/new"

	// FirstTime only makes accounts, and EachTime asks for what one has.
	FirstTime = "vouch-first"
	EachTime  = "vouch-each"
	ready     = "vouch-ready"
)

type call func(method, path string, in, out any, want ...int) error

// vouching sets up what all providers share. Of several tests' programs, the one
// that makes the first flow does the rest, and the others wait for the last.
func vouching(do call) error {
	flow := func(alias string) map[string]any {
		return map[string]any{"alias": alias, "providerId": "basic-flow", "topLevel": true, "builtIn": false}
	}
	type step struct {
		ID          string `json:"id"`
		Name        string `json:"displayName"`
		Provider    string `json:"providerId"`
		Requirement string `json:"requirement"`
	}
	steps := func(of string) (all []map[string]any, err error) {
		err = do("GET", "/authentication/flows/"+of+"/executions", nil, &all, 200)
		return all, err
	}
	require := func(top, by, value, requirement string) error {
		all, err := steps(top)
		if err != nil {
			return err
		}
		for i := len(all) - 1; i >= 0; i-- { // the newest, as a name can be there twice
			if all[i][by] == value {
				all[i]["requirement"] = requirement
				return do("PUT", "/authentication/flows/"+top+"/executions", all[i], nil, 202, 204)
			}
		}
		return fmt.Errorf("%s has no %s", top, value)
	}
	add := func(top, flow, provider string) error {
		if err := do("POST", "/authentication/flows/"+flow+"/executions/execution", map[string]any{"provider": provider}, nil, 201); err != nil {
			return err
		}
		return require(top, "providerId", provider, "REQUIRED")
	}

	err := do("POST", "/authentication/flows", flow(FirstTime), nil, 201)
	if err != nil && strings.Contains(err.Error(), " 409 ") {
		for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			var all []struct{ Alias string }
			if err := do("GET", "/authentication/flows", nil, &all, 200); err != nil {
				return err
			}
			for _, f := range all {
				if f.Alias == ready {
					return nil
				}
			}
		}
		return errors.New("the login's flows were left half made: start it anew")
	} else if err != nil {
		return err
	}
	if err := add(FirstTime, FirstTime, "idp-create-user-if-unique"); err != nil {
		return err
	}
	var all []step
	if err := do("GET", "/authentication/flows/"+FirstTime+"/executions", nil, &all, 200); err != nil {
		return err
	}
	if err := do("POST", "/authentication/executions/"+all[0].ID+"/config", map[string]any{"alias": FirstTime, "config": map[string]string{"require.password.update.after.registration": "true"}}, nil, 201); err != nil {
		return err
	}
	if err := do("POST", "/authentication/flows", flow(EachTime), nil, 201); err != nil {
		return err
	}
	for name, asks := range map[string]string{"vouch-password": "auth-password-form", "vouch-passkey": "webauthn-authenticator-passwordless"} {
		if err := do("POST", "/authentication/flows/"+EachTime+"/executions/flow", map[string]any{"alias": name, "type": "basic-flow", "provider": "registration-page-form", "description": ""}, nil, 201); err != nil {
			return err
		}
		if err := require(EachTime, "displayName", name, "CONDITIONAL"); err != nil {
			return err
		}
		for _, p := range []string{"conditional-user-configured", asks} {
			if err := add(EachTime, name, p); err != nil {
				return err
			}
		}
	}
	// Without a step that succeeds, whoever has neither would be refused.
	if err := add(EachTime, EachTime, "allow-access-authenticator"); err != nil {
		return err
	}
	// Nobody links a provider to the account they have.
	var action map[string]any
	if err := do("GET", "/authentication/required-actions/idp_link", nil, &action, 200); err != nil {
		return err
	}
	action["enabled"] = false
	if err := do("PUT", "/authentication/required-actions/idp_link", action, nil, 204); err != nil {
		return err
	}
	// One that leads nowhere and is always there: with the first one, the login adds a
	// field to what it says of every account, and some tests compare that.
	if err := do("POST", "/identity-provider/instances", provider("nowhere", "http://127.0.0.1:1", "http://127.0.0.1:1"), nil, 201); err != nil {
		return err
	}
	return do("POST", "/authentication/flows", flow(ready), nil, 201)
}

func provider(alias, redeemAt, authorizeAt string) map[string]any {
	return map[string]any{
		"alias": alias, "providerId": "oidc", "enabled": true, "trustEmail": false, "storeToken": false, "linkOnly": false, "hideOnLogin": true,
		"firstBrokerLoginFlowAlias": FirstTime, "postBrokerLoginFlowAlias": EachTime,
		"config": map[string]string{"issuer": VouchIssuer, "authorizationUrl": authorizeAt, "tokenUrl": redeemAt + "/token", "jwksUrl": redeemAt + "/certs",
			"useJwksUrl": "true", "validateSignature": "true", "clientId": "login", "clientSecret": VouchSecret, "clientAuthMethod": "client_secret_post",
			"syncMode": "IMPORT", "disableUserInfo": "true", "defaultScope": "openid"}}
}

// Provider is the login's setting for one registrar: at redeemAt it redeems codes,
// and at authorizeAt the browser gets one. Each test has its own, which is called
// what this returns.
func (s *Server) Provider(t testing.TB, redeemAt, authorizeAt string) string {
	t.Helper()
	alias := "invite-" + Name()
	a := s.Do(t, s.Admin(t), "POST", "/identity-provider/instances", provider(alias, redeemAt, authorizeAt))
	if a.Status != 201 {
		t.Fatal(a)
	}
	t.Cleanup(func() { s.Do(t, s.Admin(t), "DELETE", "/identity-provider/instances/"+alias, nil) })
	return alias
}

// OpenJoining is a new browser on its way to the login by this provider.
func (s *Server) OpenJoining(t testing.TB, provider string) *Browser {
	t.Helper()
	return s.open(t, JoinClient, JoinReturn, joining(provider))
}

func joining(provider string) url.Values {
	return url.Values{"kc_idp_hint": {provider}, "code_challenge_method": {"S256"}, "code_challenge": {strings.Repeat("v", 43)}}
}

// Join sends the same browser that way again, and Visit to the client "app".
func (b *Browser) Join(s *Server, provider string) {
	b.t.Helper()
	b.to(s, JoinClient, JoinReturn, joining(provider))
}
func (b *Browser) Visit(s *Server) { b.t.Helper(); b.to(s, "app", callback, url.Values{}) }

// Link is how somebody who is signed in would link the provider to their account.
func (b *Browser) Link(s *Server, provider string) {
	b.t.Helper()
	b.to(s, JoinClient, JoinReturn, url.Values{"kc_action": {"idp_link:" + provider}, "code_challenge_method": {"S256"}, "code_challenge": {strings.Repeat("v", 43)}})
}

// Page is the last one.
func (b *Browser) Page() string { return b.page }

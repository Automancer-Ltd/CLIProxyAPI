package cliproxy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	sdkauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// switchableHubAuthority stands in for the hub grant store: while allow is
// false, every dispatch-time check refuses, as after an authority change or stop.
type switchableHubAuthority struct {
	allow atomic.Bool
}

func (h *switchableHubAuthority) Authorize(context.Context, *coreauth.Auth) error {
	if h.allow.Load() {
		return nil
	}
	return errors.New("hub authority lost")
}

func (h *switchableHubAuthority) Refresh(_ context.Context, _ *coreauth.Auth, _ func(context.Context, *coreauth.Auth) (*coreauth.Auth, error)) (*coreauth.Auth, error) {
	return nil, errors.New("hub refresh not expected in probe fence test")
}

// TestAICodeProbeTokenExchangeFencedByHubAuthority proves that the AICode
// background probe's refresh_token exchange reaches no provider once the hub
// authority is lost, and still reaches it while the authority is held.
func TestAICodeProbeTokenExchangeFencedByHubAuthority(t *testing.T) {
	var providerCalls atomic.Int32
	token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		providerCalls.Add(1)
		_, _ = fmt.Fprint(w, `{"access_token":"fence-token","expires_in":3600,"scope":"https://www.googleapis.com/auth/aicode"}`)
	}))
	t.Cleanup(token.Close)
	old := antigravityAICodeTokenEndpoint
	antigravityAICodeTokenEndpoint = token.URL
	t.Cleanup(func() { antigravityAICodeTokenEndpoint = old })

	authority := &switchableHubAuthority{}
	authority.allow.Store(true)
	auth := &coreauth.Auth{ID: "hub-fence-aicode.json", Provider: "antigravity", HubAuthority: authority}

	// Control: with the authority held, the exchange does reach the provider.
	tok, _, errOK := acquireAntigravityAICodeAccessToken(t.Context(), auth, "cred-hub-fence-control", "rt-hub-fence-control", "direct")
	if errOK != nil || tok != "fence-token" || providerCalls.Load() != 1 {
		t.Fatalf("control exchange = (%q, %v) calls=%d, want token with one provider call", tok, errOK, providerCalls.Load())
	}

	// Authority lost: a queued probe must fail at dispatch and reach no provider.
	authority.allow.Store(false)
	tok, status, errLost := acquireAntigravityAICodeAccessToken(t.Context(), auth, "cred-hub-fence-lost", "rt-hub-fence-lost", "direct")
	if errLost == nil || tok != "" {
		t.Fatalf("exchange after authority loss = (%q, %v), want refusal", tok, errLost)
	}
	if status != sdkauth.AntigravityProbeStatusTransientError {
		t.Fatalf("exchange after authority loss status = %v, want transient", status)
	}
	if got := providerCalls.Load(); got != 1 {
		t.Fatalf("provider calls after authority loss = %d, want 1 (only the control)", got)
	}
}

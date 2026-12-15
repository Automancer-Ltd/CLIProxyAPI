package cliproxy

import (
	"testing"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

// A valid legacy accessToken record passes readiness, so probe admission must accept it too (review of PR #104).
func TestEstateAntigravityLegacyTokenProbeAdmission(t *testing.T) {
	svc := &Service{cfg: &config.Config{}, coreManager: coreauth.NewManager(nil, nil, nil)}
	auth := antigravityTestAuth(t.Name(), "http://127.0.0.1:1")
	auth.Metadata["accessToken"] = auth.Metadata["access_token"]
	delete(auth.Metadata, "access_token")
	auth, err := svc.coreManager.Register(t.Context(), auth)
	if err != nil {
		t.Fatal(err)
	}
	if shouldSkipAntigravityModelProbe(auth, antigravityNowFunc()) {
		t.Fatal("fixture must pass the readiness check")
	}

	t.Run("queue", func(t *testing.T) {
		// A running worker keeps the queued successor in memory without any HTTP.
		svc.antigravityRefreshPending = map[string]*antigravityModelRefreshRequest{auth.ID: nil}
		svc.queueAntigravityModelRefresh(t.Context(), auth, "antigravity")
		if svc.antigravityRefreshPending[auth.ID] == nil {
			t.Fatal("valid legacy token was dropped at queue admission")
		}
	})
	t.Run("connected", func(t *testing.T) {
		key := svc.antigravityCapabilityKey(auth)
		_, finish, active, _ := svc.beginAntigravityAccountProbe(t.Context(), auth, key, "fixture-flight", coreauth.AntigravityAccessToken(auth))
		defer finish()
		if !active {
			t.Fatal("valid legacy token was dropped at connection admission")
		}
	})
}

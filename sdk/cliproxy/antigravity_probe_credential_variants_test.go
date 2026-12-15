package cliproxy

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

// Every credential form the readiness check accepts reaches the catalog request (reviews of PR #104).
func TestEstateAntigravityProbeCredentialVariantsReachHTTP(t *testing.T) {
	mutations := []struct {
		name string
		set  func(*coreauth.Auth)
	}{
		{"canonical", func(a *coreauth.Auth) { a.Metadata["access_token"] = "fixture-token" }},
		{"legacy", func(a *coreauth.Auth) { a.Metadata["accessToken"] = "fixture-token" }},
		{"attribute_api_key", func(a *coreauth.Auth) {
			a.Attributes[coreauth.AttributeAuthKind] = coreauth.AuthKindAPIKey
			a.Attributes[coreauth.AttributeAPIKey] = "fixture-token"
		}},
		{"attribute_api_key_nil_metadata", func(a *coreauth.Auth) {
			a.Metadata = nil
			a.Attributes[coreauth.AttributeAuthKind] = coreauth.AuthKindAPIKey
			a.Attributes[coreauth.AttributeAPIKey] = "fixture-token"
		}},
	}
	for _, m := range mutations {
		t.Run(m.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				_, _ = w.Write([]byte(`{"models":{"allowed":{}}}`))
			}))
			defer server.Close()
			svc := &Service{cfg: &config.Config{}, coreManager: coreauth.NewManager(nil, nil, nil)}
			a := antigravityTestAuth(t.Name(), server.URL)
			delete(a.Metadata, "access_token")
			m.set(a)
			a, err := svc.coreManager.Register(t.Context(), a)
			if err != nil {
				t.Fatal(err)
			}
			if shouldSkipAntigravityModelProbe(a, antigravityNowFunc()) {
				t.Fatal("fixture does not pass readiness")
			}
			got := svc.fetchAntigravityModelCapabilityHintsForAuth(t.Context(), a)
			if _, ok := got.ModelIDs["allowed"]; !ok || calls.Load() != 1 {
				t.Fatalf("expected one catalog request and model discovery, got %d requests and models %v", calls.Load(), got.ModelIDs)
			}
		})
	}
}

package cliproxy

import (
	"context"
	"testing"

	internalregistry "github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

// A usage-only group (the Stencil omp pass, t42450) is an openai-compatibility group
// with no models: its key is polled for usage, but it registers no model, so no
// listing shows it and no request, pinned or not, can be routed to it.
func TestOpenAICompatGroupWithoutModelsServesNothing(t *testing.T) {
	service := &Service{
		cfg: &config.Config{
			OpenAICompatibility: []config.OpenAICompatibility{{Name: "stencil", BaseURL: "https://cloud.stencil.so/v1"}},
		},
	}
	auth := &coreauth.Auth{
		ID:       "auth-stencil-usage-only",
		Provider: "openai-compatibility",
		Status:   coreauth.StatusActive,
		Attributes: map[string]string{
			"auth_kind":    "api_key",
			"source":       "config:stencil[1]",
			"base_url":     "https://cloud.stencil.so/v1",
			"compat_name":  "stencil",
			"provider_key": "stencil",
		},
	}
	modelRegistry := internalregistry.GetGlobalRegistry()
	modelRegistry.UnregisterClient(auth.ID)
	t.Cleanup(func() { modelRegistry.UnregisterClient(auth.ID) })

	service.registerModelsForAuth(context.Background(), auth)

	if models := modelRegistry.GetModelsForClient(auth.ID); len(models) != 0 {
		t.Fatalf("usage-only group registered %d models, want none", len(models))
	}
	for _, id := range []string{"stencil", "stencil/stencil", "gpt-5.5", "claude-opus-5-5"} {
		if modelRegistry.ClientSupportsModel(auth.ID, id) {
			t.Fatalf("usage-only group supports %q", id)
		}
	}
	if models := modelRegistry.GetAvailableModelsByProvider("stencil"); len(models) != 0 {
		t.Fatalf("provider stencil lists %d models, want none", len(models))
	}
}

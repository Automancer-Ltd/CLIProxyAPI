package auth

import (
	"context"
	"net/http"
	"testing"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

// Refusing a non-Claude-Code client must stop at the first credential and leave every
// credential untouched, even when an operator rule would rotate and cool down on a 403.
func TestClaudeCodeOnlyRefusalStopsWithoutCoolingOrCounting(t *testing.T) {
	const model = "claude-code-only-test-model"
	refusal := NewClaudeCodeOnlyRefusal("Claude subscriptions on this hub serve only Claude Code")
	rule := []internalconfig.RequestScopedErrorRule{{Status: http.StatusForbidden, Action: "continue-and-cooldown"}}
	first := &Auth{ID: "claude-code-only-a", Provider: "claude", Metadata: map[string]any{"request_scoped_errors": rule}}
	second := &Auth{ID: "claude-code-only-b", Provider: "claude", Metadata: map[string]any{"request_scoped_errors": rule}}
	exec := &authFallbackExecutor{id: "claude",
		executeErrors:    map[string]error{first.ID: refusal, second.ID: refusal},
		countTokenErrors: map[string]error{first.ID: refusal, second.ID: refusal}}
	m := NewManager(nil, &ConsumeFirstSelector{}, nil)
	m.RegisterExecutor(exec)
	reg := registry.GetGlobalRegistry()
	for _, auth := range []*Auth{first, second} {
		reg.RegisterClient(auth.ID, "claude", []*registry.ModelInfo{{ID: model}})
		t.Cleanup(func() { reg.UnregisterClient(auth.ID) })
		if _, errRegister := m.Register(context.Background(), auth); errRegister != nil {
			t.Fatalf("register %s: %v", auth.ID, errRegister)
		}
	}
	m.SetConfig(&internalconfig.Config{})

	if _, err := m.Execute(context.Background(), []string{"claude"}, cliproxyexecutor.Request{Model: model}, cliproxyexecutor.Options{}); statusOf(err) != http.StatusForbidden {
		t.Fatalf("Execute error = %v (status %d), want 403", err, statusOf(err))
	}
	if _, err := m.ExecuteCount(context.Background(), []string{"claude"}, cliproxyexecutor.Request{Model: model}, cliproxyexecutor.Options{}); statusOf(err) != http.StatusForbidden {
		t.Fatalf("ExecuteCount error = %v (status %d), want 403", err, statusOf(err))
	}
	exec.mu.Lock()
	calls := len(exec.executeCalls)
	exec.mu.Unlock()
	if calls != 1 {
		t.Fatalf("Execute tried %d credentials, want 1 (no rotation)", calls)
	}
	for _, id := range []string{first.ID, second.ID} {
		auth, ok := m.GetByID(id)
		if !ok {
			t.Fatalf("credential %s missing", id)
		}
		if auth.Failed != 0 || auth.Unavailable || !auth.NextRetryAfter.IsZero() {
			t.Fatalf("credential %s was marked: failed=%d unavailable=%v next_retry=%v", id, auth.Failed, auth.Unavailable, auth.NextRetryAfter)
		}
		for name, state := range auth.ModelStates {
			if state != nil && (state.Unavailable || !state.NextRetryAfter.IsZero()) {
				t.Fatalf("credential %s model %s cooled down: %+v", id, name, state)
			}
		}
	}
}

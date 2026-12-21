package registry

import "testing"

func TestClaude56RegisteredAndPreservedOnRemoteLoad(t *testing.T) {
	// Embedded catalog includes both models.
	for _, id := range []string{"claude-opus-5-6", "claude-sonnet-5-6"} {
		info := LookupStaticModelInfoByChannel(id, "claude")
		if info == nil {
			t.Fatalf("LookupStaticModelInfoByChannel(%q, claude) = nil, want model info", id)
		}
		if info.Thinking == nil || info.Thinking.ZeroAllowed || !info.Thinking.DynamicAllowed {
			t.Fatalf("%s thinking support = %+v, want adaptive-only (ZeroAllowed=false, DynamicAllowed=true)", id, info.Thinking)
		}
	}

	// Remote catalog without 5.6 still retains both via withMissingClaudeBuiltins.
	merged := withMissingClaudeBuiltins([]*ModelInfo{{ID: "claude-opus-5-5", Object: "model", OwnedBy: "anthropic", Type: "claude"}})
	found := map[string]bool{}
	for _, m := range merged {
		found[m.ID] = true
	}
	for _, id := range []string{"claude-opus-5-5", "claude-opus-5-6", "claude-sonnet-5-6"} {
		if !found[id] {
			t.Fatalf("merged catalog missing %q", id)
		}
	}

	// Existing remote entry is preserved rather than overwritten.
	remote := &ModelInfo{ID: "claude-opus-5-6", DisplayName: "Upstream Opus 5.6"}
	kept := withMissingClaudeBuiltins([]*ModelInfo{remote})
	for _, m := range kept {
		if m.ID == "claude-opus-5-6" && m.DisplayName != "Upstream Opus 5.6" {
			t.Fatalf("remote entry overwritten: got %q, want Upstream Opus 5.6", m.DisplayName)
		}
	}

	// publishCatalogBytes (remote refresh path) retains both models when absent remotely.
	modelsCatalogStore.mu.RLock()
	orig := modelsCatalogStore.data
	modelsCatalogStore.mu.RUnlock()
	defer func() {
		modelsCatalogStore.mu.Lock()
		modelsCatalogStore.data = orig
		modelsCatalogStore.mu.Unlock()
	}()
	payload := []byte(`{"claude":[{"id":"claude-opus-5-5","object":"model","owned_by":"anthropic","type":"claude"}],"gemini":[],"vertex":[],"aistudio":[],"codex-free":[],"codex-team":[],"codex-plus":[],"codex-pro":[],"copilot":[],"kimi":[],"antigravity":[],"xai":[],"meta":[],"google-ultra":[]}`)
	if _, err := publishCatalogBytes(payload); err != nil {
		t.Fatalf("publishCatalogBytes failed: %v", err)
	}
	for _, id := range []string{"claude-opus-5-6", "claude-sonnet-5-6"} {
		if LookupStaticModelInfoByChannel(id, "claude") == nil {
			t.Fatalf("publishCatalogBytes dropped %q", id)
		}
	}
}

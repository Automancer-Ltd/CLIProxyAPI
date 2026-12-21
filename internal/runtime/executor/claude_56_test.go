package executor

import "testing"

func TestClaude56Capabilities(t *testing.T) {
	for _, model := range []string{
		"claude-opus-5-6",
		"claude-opus-5-6-20261221",
		"claude-opus-5-6[1m]",
		"claude-sonnet-5-6",
		"claude-sonnet-5-6-20261221",
		"claude-sonnet-5-6[1m]",
	} {
		if !isClaudePreservedThinkingModel(model) {
			t.Fatalf("isClaudePreservedThinkingModel(%q) = false, want true", model)
		}
		if !claudeModelUsesProgressDisplay(model) {
			t.Fatalf("claudeModelUsesProgressDisplay(%q) = false, want true", model)
		}
		if !claudeModelHasPerTurnEffort(model) {
			t.Fatalf("claudeModelHasPerTurnEffort(%q) = false, want true", model)
		}
		if !claudeThinkingTypeAcceptsBlockBinding(model, "adaptive") {
			t.Fatalf("claudeThinkingTypeAcceptsBlockBinding(%q, adaptive) = false, want true", model)
		}
		if claudeThinkingTypeAcceptsBlockBinding(model, "enabled") {
			t.Fatalf("claudeThinkingTypeAcceptsBlockBinding(%q, enabled) = true, want false", model)
		}
	}
	if isClaudeOpus55Model("claude-opus-5-6") || isClaudeSonnet55Model("claude-sonnet-5-6") || isClaudeSonnet5Model("claude-sonnet-5-6") {
		t.Fatalf("5.6 model matched older 5.x helper")
	}
}

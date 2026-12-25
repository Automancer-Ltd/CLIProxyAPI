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
}

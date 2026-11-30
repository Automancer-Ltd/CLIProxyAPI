package helps

import (
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

// t30279: Mistral rejects reasoning_content on assistant history messages with 422 extra_forbidden.
func TestApplyPayloadConfig_MistralDropsAssistantReasoningContent(t *testing.T) {
	cfg := &config.Config{Payload: config.PayloadConfig{Filter: []config.PayloadFilterRule{{
		Models: []config.PayloadModelRule{{Name: "mistral-*", Protocol: "openai"}},
		Params: []string{`messages.#(role=="assistant")#.reasoning_content`},
	}}}}
	in := []byte(`{"model":"mistral-large-4","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"","reasoning_content":"think A","tool_calls":[{"id":"x"}]},{"role":"tool","content":"ok","tool_call_id":"x"},{"role":"assistant","content":"done","reasoning_content":"think B"}]}`)
	out := string(ApplyPayloadConfigWithRoot(cfg, "mistral-large-4", "openai", "", in, nil, "", ""))
	if strings.Contains(out, "reasoning_content") {
		t.Fatalf("reasoning_content left in: %s", out)
	}
	if !strings.Contains(out, `"tool_calls"`) || !strings.Contains(out, `"done"`) {
		t.Fatalf("other fields lost: %s", out)
	}
	other := string(ApplyPayloadConfigWithRoot(cfg, "deepseek-v4.1-flash", "openai", "", in, nil, "", ""))
	if !strings.Contains(other, "reasoning_content") {
		t.Fatalf("non-Mistral model was filtered: %s", other)
	}
}

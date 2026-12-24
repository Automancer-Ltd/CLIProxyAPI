package executor

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

// Devin's Gemini backend rejects array "type" keywords in tool schemas, so a
// Gemini-family request must reach the wire with the array rewritten, while
// other Devin models keep the schema exactly as declared. The rewrite runs
// before the payload rules, so a payload-config rule still wins (checked by
// TestDevinGeminiToolSchemaRewriteRunsBeforePayloadConfig).
func TestDevinExecutorRewritesArrayToolTypesForGeminiModelsOnly(t *testing.T) {
	const grepSchema = `{"type":"object","properties":{"pattern":{"type":"string"},"skip":{"type":["number","null"]}}}`
	payload := `{"model":"devin/gemini-4-neon","input":[{"type":"user_input","content":[{"type":"text","text":"hi"}]}],` +
		`"tools":[{"name":"grep","description":"search","parameters":` + grepSchema + `}]}`
	auth := &cliproxyauth.Auth{ID: "devin-gemini-schema", Provider: "devin", Attributes: map[string]string{"api_key": "test-key"}}
	exec := NewDevinExecutor(&config.Config{})

	for _, tc := range []struct {
		name   string
		model  string
		want   []string
		forbid []string
	}{
		{
			name:   "gemini-4-neon rewrites",
			model:  "devin/gemini-4-neon",
			want:   []string{`"type":"number"`, `"nullable":true`},
			forbid: []string{`["number","null"]`},
		},
		{
			name:   "gemini-helium rewrites",
			model:  "devin/gemini-helium",
			want:   []string{`"type":"number"`, `"nullable":true`},
			forbid: []string{`["number","null"]`},
		},
		{
			name:   "swe-2-1 keeps the declared schema",
			model:  "devin/swe-2-1",
			want:   []string{`["number","null"]`},
			forbid: []string{`"nullable":true`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := cliproxyexecutor.Request{Model: tc.model, Payload: []byte(payload)}
			opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatInteractions}
			httpReq, _, logBody, err := exec.prepareDevinHTTPRequest(context.Background(), auth, req, opts)
			if err != nil {
				t.Fatalf("prepareDevinHTTPRequest: %v", err)
			}
			body, errRead := io.ReadAll(httpReq.Body)
			if errRead != nil {
				t.Fatalf("read body: %v", errRead)
			}
			for _, w := range tc.want {
				if !strings.Contains(string(body), w) {
					t.Fatalf("wire body missing %q:\n%s", w, body)
				}
			}
			for _, f := range tc.forbid {
				if strings.Contains(string(body), f) {
					t.Fatalf("wire body still contains %q:\n%s", f, body)
				}
			}
			// The recorded upstream log body carries the rewritten schema too.
			if strs := string(logBody); strings.Contains(strs, `"nullable":true`) != strings.Contains(tc.model, "gemini") {
				t.Fatalf("log body nullable mismatch for %s: %s", tc.model, strs)
			}
		})
	}
}

func TestDevinGeminiToolSchemaRewriteRunsBeforePayloadConfig(t *testing.T) {
	const grepSchema = `{"type":"object","properties":{"skip":{"type":["number","null"]}}}`
	payload := `{"model":"devin/gemini-4-neon","input":[{"type":"user_input","content":[{"type":"text","text":"hi"}]}],` +
		`"tools":[{"name":"grep","description":"search","parameters":` + grepSchema + `}]}`
	cfg := &config.Config{
		Payload: config.PayloadConfig{
			Override: []config.PayloadRule{{ //nolint:gosec // test config, no secret
				Models: []config.PayloadModelRule{{Name: "devin/gemini-4-neon", Protocol: "devin"}},
				Params: map[string]any{"tools.0.parameters.properties.skip.type": "integer"},
			}},
		},
	}
	auth := &cliproxyauth.Auth{ID: "devin-gemini-schema-order", Provider: "devin", Attributes: map[string]string{"api_key": "test-key"}}
	exec := NewDevinExecutor(cfg)
	req := cliproxyexecutor.Request{Model: "devin/gemini-4-neon", Payload: []byte(payload)}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatInteractions}
	httpReq, _, _, err := exec.prepareDevinHTTPRequest(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("prepareDevinHTTPRequest: %v", err)
	}
	body, errRead := io.ReadAll(httpReq.Body)
	if errRead != nil {
		t.Fatalf("read body: %v", errRead)
	}
	if !strings.Contains(string(body), `"type":"integer"`) {
		t.Fatalf("payload config did not win over the rewrite:\n%s", body)
	}
}

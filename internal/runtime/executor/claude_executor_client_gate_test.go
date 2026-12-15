package executor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

// Claude subscriptions may be used only through Claude Code: in refuse mode another
// client's request must never reach Anthropic, and must not cool the credential down.
func TestClaudeCodeOnlyGate(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-haiku-4-5-20251001","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer server.Close()

	nativePayload := []byte(`{"model":"claude-haiku-4-5-20251001","max_tokens":1,"messages":[{"role":"user","content":"hi"}],"metadata":{"user_id":"` + strings.ReplaceAll(claudeNativeHelperUserID, `"`, `\"`) + `"}}`)
	nativeHeaders := claudeNativeHelperHeaders(claudeNativeHelperCoreBetas+",claude-code-20250219", "gzip, deflate, br, zstd")
	otherPayload := []byte(`{"model":"claude-haiku-4-5-20251001","max_tokens":1,"messages":[{"role":"user","content":"hi"}]}`)
	otherHeaders := http.Header{"User-Agent": {"codex_cli_rs/0.200.0"}, "Content-Type": {"application/json"}}
	versionHeaders := func(userAgent string) http.Header {
		headers := nativeHeaders.Clone()
		headers.Set("User-Agent", userAgent)
		return headers
	}
	helperHeaders := claudeNativeHelperHeaders("oauth-2025-04-20,interleaved-thinking-2025-05-14", "gzip")
	helperHeaders.Set("User-Agent", "claude-cli/2.3.4 (external, sdk-cli)")
	apiKeyAuth := &cliproxyauth.Auth{ID: "api-key", Attributes: map[string]string{"api_key": "sk-ant-api03-test", "base_url": server.URL}}

	for _, test := range []struct {
		name    string
		mode    string
		auth    *cliproxyauth.Auth
		headers http.Header
		payload []byte
		refused bool
	}{
		{name: "serve by default", auth: claudeNativeHelperOAuthAuth(server.URL), headers: otherHeaders, payload: otherPayload},
		{name: "watch serves other clients", mode: "watch", auth: claudeNativeHelperOAuthAuth(server.URL), headers: otherHeaders, payload: otherPayload},
		{name: "unknown mode acts as watch", mode: "refuze", auth: claudeNativeHelperOAuthAuth(server.URL), headers: otherHeaders, payload: otherPayload},
		{name: "refuse other clients", mode: "refuse", auth: claudeNativeHelperOAuthAuth(server.URL), headers: otherHeaders, payload: otherPayload, refused: true},
		{name: "refuse serves Claude Code", mode: "refuse", auth: claudeNativeHelperOAuthAuth(server.URL), headers: nativeHeaders, payload: nativePayload},
		{name: "refuse serves an older Claude Code", mode: "refuse", auth: claudeNativeHelperOAuthAuth(server.URL), headers: versionHeaders("claude-cli/2.1.200 (external, cli)"), payload: nativePayload},
		{name: "refuse serves a newer Claude Code", mode: "refuse", auth: claudeNativeHelperOAuthAuth(server.URL), headers: versionHeaders("claude-cli/2.2.0 (external, cli)"), payload: nativePayload},
		{name: "refuse serves an unmeasured Claude Code helper", mode: "refuse", auth: claudeNativeHelperOAuthAuth(server.URL), headers: helperHeaders, payload: nativePayload},
		{name: "refuse leaves API keys alone", mode: "refuse", auth: apiKeyAuth, headers: otherHeaders, payload: otherPayload},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := hits.Load()
			cfg := &config.Config{}
			cfg.Claude.NonClaudeCodeClients = test.mode
			_, err := NewClaudeExecutor(cfg).Execute(context.Background(), test.auth, cliproxyexecutor.Request{
				Model: "claude-haiku-4-5-20251001", Payload: test.payload,
			}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatClaude, OriginalRequest: test.payload, Headers: test.headers})
			reached := hits.Load() > before
			if !test.refused {
				if err != nil || !reached {
					t.Fatalf("want served upstream; err = %v, reached = %v", err, reached)
				}
				return
			}
			var refusal interface {
				StatusCode() int
				IsRequestScoped() bool
			}
			if !errors.As(err, &refusal) || refusal.StatusCode() != http.StatusForbidden || !refusal.IsRequestScoped() {
				t.Fatalf("want request-scoped 403, got %v", err)
			}
			if reached {
				t.Fatal("refused request reached upstream")
			}
		})
	}
}

// Streaming and token counting refuse the same way, before anything reaches upstream.
func TestClaudeCodeOnlyGateStreamAndCount(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer server.Close()
	cfg := &config.Config{}
	cfg.Claude.NonClaudeCodeClients = "refuse"
	ex := NewClaudeExecutor(cfg)
	payload := []byte(`{"model":"claude-haiku-4-5-20251001","max_tokens":1,"messages":[{"role":"user","content":"hi"}]}`)
	req := cliproxyexecutor.Request{Model: "claude-haiku-4-5-20251001", Payload: payload}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatClaude, OriginalRequest: payload, Headers: http.Header{"User-Agent": {"pi/1.0"}}}
	_, errStream := ex.ExecuteStream(context.Background(), claudeNativeHelperOAuthAuth(server.URL), req, opts)
	_, errCount := ex.CountTokens(context.Background(), claudeNativeHelperOAuthAuth(server.URL), req, opts)
	for name, err := range map[string]error{"ExecuteStream": errStream, "CountTokens": errCount} {
		var withStatus interface{ StatusCode() int }
		if !errors.As(err, &withStatus) || withStatus.StatusCode() != http.StatusForbidden {
			t.Fatalf("%s error = %v, want 403", name, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("refused requests reached upstream %d times", hits.Load())
	}
}

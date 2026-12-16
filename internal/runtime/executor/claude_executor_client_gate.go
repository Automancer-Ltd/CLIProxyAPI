package executor

import (
	"context"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	log "github.com/sirupsen/logrus"
)

const claudeCodeOnlyMessage = "Claude subscriptions on this hub serve only Claude Code; this request did not come from Claude Code"

// claudeCodeOnlyGate applies upstream.claude.non-claude-code-clients to Claude
// subscription (OAuth) credentials, which may be used only through Claude Code. It runs
// before any translation or upstream call. "watch" logs each request it would refuse,
// with the identity the request claims; "refuse" answers 403. The refusal is
// request-scoped, so no credential cools down and rotation stops at once.
func (e *ClaudeExecutor) claudeCodeOnlyGate(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, countTokens bool) error {
	mode := helps.ClaudeNonClaudeCodeMode(e.cfg)
	if mode == helps.ClaudeNonClaudeCodeServe {
		return nil
	}
	apiKey, _ := claudeCreds(auth)
	if !resolveClaudeFingerprintPolicy(e.cfg, auth, apiKey).AuthIsOAuthToken {
		return nil
	}
	payload := req.Payload
	if len(opts.OriginalRequest) > 0 {
		payload = opts.OriginalRequest
	}
	headers, detection := detectIncomingClaudeCodeRequest(ctx, opts.Headers, payload, countTokens, e.cfg)
	if helps.IsClaudeCodeClient(headers, detection) {
		return nil
	}
	fields := log.Fields{
		"operation":        "claude_code_only",
		"mode":             mode,
		"model":            req.Model,
		"source_format":    opts.SourceFormat.String(),
		"user_agent":       headers.Get("User-Agent"),
		"x_app":            headers.Get("X-App"),
		"entrypoint":       detection.Entrypoint,
		"cli_user_agent":   detection.UserAgent,
		"claude_code_beta": detection.BetasPresent,
		"metadata_user_id": detection.MetadataUserID,
	}
	if ginCtx, ok := ctx.Value("gin").(*gin.Context); ok && ginCtx != nil && ginCtx.Request != nil {
		fields["path"] = ginCtx.Request.URL.Path
		fields["client_ip"] = ginCtx.ClientIP()
	}
	if mode == helps.ClaudeNonClaudeCodeWatch {
		helps.LogWithRequestID(ctx).WithFields(fields).Warn("claude-code-only: would refuse a request that is not from Claude Code")
		return nil
	}
	helps.LogWithRequestID(ctx).WithFields(fields).Warn("claude-code-only: refused a request that is not from Claude Code")
	return cliproxyauth.NewClaudeCodeOnlyRefusal(claudeCodeOnlyMessage)
}

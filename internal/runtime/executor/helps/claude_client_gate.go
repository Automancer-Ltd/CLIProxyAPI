package helps

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

// Modes for upstream.claude.non-claude-code-clients: what the hub does with a request
// for a Claude subscription (OAuth) credential that does not come from Claude Code.
const (
	// ClaudeNonClaudeCodeServe serves it (cloaked by default). Unset means serve.
	ClaudeNonClaudeCodeServe = "serve"
	// ClaudeNonClaudeCodeWatch serves it and logs the identity the request claims.
	ClaudeNonClaudeCodeWatch = "watch"
	// ClaudeNonClaudeCodeRefuse answers 403 before any upstream call.
	ClaudeNonClaudeCodeRefuse = "refuse"
)

// ClaudeNonClaudeCodeMode returns the configured mode. An unknown value is treated as
// watch, so a typo never silently serves without a record nor refuses real traffic.
func ClaudeNonClaudeCodeMode(cfg *config.Config) string {
	if cfg == nil {
		return ClaudeNonClaudeCodeServe
	}
	switch mode := strings.ToLower(strings.TrimSpace(cfg.Claude.NonClaudeCodeClients)); mode {
	case "", ClaudeNonClaudeCodeServe:
		return ClaudeNonClaudeCodeServe
	case ClaudeNonClaudeCodeRefuse:
		return ClaudeNonClaudeCodeRefuse
	default:
		return ClaudeNonClaudeCodeWatch
	}
}

package helps

import (
	"net/http"
	"strings"
	"sync"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	log "github.com/sirupsen/logrus"
)

var warnedClaudeNonClaudeCodeModes sync.Map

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
	case ClaudeNonClaudeCodeWatch:
		return ClaudeNonClaudeCodeWatch
	default:
		if _, warned := warnedClaudeNonClaudeCodeModes.LoadOrStore(mode, true); !warned {
			log.Warnf("upstream.claude.non-claude-code-clients: unknown value %q acts as %q", mode, ClaudeNonClaudeCodeWatch)
		}
		return ClaudeNonClaudeCodeWatch
	}
}

// IsClaudeCodeClient reports whether a request comes from Claude Code, for the
// Claude-Code-only gate. It accepts whatever the detector confirms, and also any
// claude-cli version with X-App cli or cli-bg plus one Claude Code marker (its beta,
// a metadata.user_id or its session header). The detector's measured version window
// and helper beta profiles protect the uncloaked passthrough fingerprint and lag new
// releases, so they must not decide identity: a Claude Code update would be refused.
// Like the detector, it reads only what the client sends, so a client that imitates
// Claude Code passes.
func IsClaudeCodeClient(headers http.Header, detection ClaudeCodeRequestDetection) bool {
	if detection.Confirmed || detection.ConfirmedShape {
		return true
	}
	if !detection.XAppCLI {
		return false
	}
	if _, ok := parseClaudeCodeUserAgent(headerValue(headers, "User-Agent")); !ok {
		return false
	}
	return detection.BetasPresent || detection.MetadataUserID || headerValue(headers, "X-Claude-Code-Session-Id") != ""
}

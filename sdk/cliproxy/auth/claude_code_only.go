package auth

import (
	"errors"
	"net/http"
)

const claudeCodeOnlyRefusedCode = "claude_code_only_refused"

// claudeCodeOnlyRefusal is the Claude-Code-only gate's 403 (upstream.claude.non-claude-code-clients:
// refuse). It is request-scoped, so rotation stops at once, and it is exempt from operator
// request-scoped-errors rules and from result accounting: refusing a client is not a credential
// failure, never cools a credential down and never counts against it.
type claudeCodeOnlyRefusal struct{ base *Error }

func (e claudeCodeOnlyRefusal) Error() string         { return e.base.Error() }
func (e claudeCodeOnlyRefusal) Unwrap() error         { return e.base }
func (e claudeCodeOnlyRefusal) StatusCode() int       { return e.base.StatusCode() }
func (e claudeCodeOnlyRefusal) IsRequestScoped() bool { return true }

// NewClaudeCodeOnlyRefusal returns the gate's refusal with message as the client-facing text.
func NewClaudeCodeOnlyRefusal(message string) error {
	return claudeCodeOnlyRefusal{base: NewRequestScopedError(message, http.StatusForbidden)}
}

func isClaudeCodeOnlyRefusal(err error) bool {
	_, refused := errors.AsType[claudeCodeOnlyRefusal](err)
	return refused
}

func claudeCodeOnlyRefused(result Result) bool {
	return result.Error != nil && result.Error.Code == claudeCodeOnlyRefusedCode
}

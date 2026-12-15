package executor

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// Regressions found by the independent review of the 15 Dec 2026 upstream sync (PR #104).

type estateReviewTransport func(*http.Request) (*http.Response, error)

func (f estateReviewTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestEstateAntigravityLegacyAccessTokenAliasIsUsed(t *testing.T) {
	calls := 0
	ctx := context.WithValue(context.Background(), "cliproxy.roundtripper", estateReviewTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(`{"access_token":"fixture-new-access","expires_in":3600}`))}, nil
	}))
	a := &cliproxyauth.Auth{Provider: "antigravity", Metadata: map[string]any{
		"accessToken": "fixture-old-access", "refresh_token": "fixture-refresh", "expired": time.Now().Add(time.Hour).Format(time.RFC3339),
	}}
	got, _, _, err := NewAntigravityExecutor(&config.Config{}).ensureAccessTokenWithOptions(ctx, a, false)
	if err != nil || got == "" {
		t.Fatalf("legacy accessToken record gave token %q, error %v (exchanges %d)", got, err, calls)
	}
}

func TestEstateCodexForcedRefreshOfRejectedGrantWithoutExpiry(t *testing.T) {
	a := &cliproxyauth.Auth{Provider: "codex", RejectedRefreshToken: "fixture-rejected", Metadata: map[string]any{
		"access_token": "fixture-stale", "refresh_token": "fixture-rejected",
	}}
	got, err := NewCodexExecutor(&config.Config{}).Refresh(cliproxyauth.WithForceRefresh(context.Background()), a)
	if got != nil || err == nil {
		t.Fatalf("forced refresh of a rejected grant returned credential=%v error=%v; want sign-in required", got != nil, err)
	}
}

func TestEstateAntigravity401RecoveryUsesLegacyAccessTokenAlias(t *testing.T) {
	ctx := context.WithValue(context.Background(), "cliproxy.roundtripper", estateReviewTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(`{"access_token":"fixture-new-access","expires_in":3600}`))}, nil
	}))
	a := &cliproxyauth.Auth{Provider: "antigravity", Metadata: map[string]any{
		"accessToken": "fixture-current-access", "expired": time.Now().Add(time.Hour).Format(time.RFC3339),
	}}
	token, _, err := NewAntigravityExecutor(&config.Config{}).forceRefreshAntigravityTokenOn401(ctx, a, false, "fixture-previous-access")
	if err != nil || token != "fixture-current-access" {
		t.Fatalf("401 recovery with a newer legacy accessToken = %q, %v; want the stored token reused", token, err)
	}
}

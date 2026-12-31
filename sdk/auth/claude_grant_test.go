package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	claudeauth "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/claude"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func refreshClaudeFixtureAuth() *cliproxyauth.Auth {
	return &cliproxyauth.Auth{
		ID:        "claude-seat.json",
		Provider:  "claude",
		CreatedAt: time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC),
		Metadata: map[string]any{
			"access_token":  "old-access",
			"refresh_token": "old-refresh",
			"expired":       time.Date(2026, 11, 24, 17, 0, 0, 0, time.UTC).Format(time.RFC3339),
		},
	}
}

func refreshClaudeExchange(td *claudeauth.ClaudeTokenData) func(context.Context, *cliproxyauth.Auth, string) (*claudeauth.ClaudeTokenData, error) {
	return func(context.Context, *cliproxyauth.Auth, string) (*claudeauth.ClaudeTokenData, error) {
		return td, nil
	}
}

// Refreshing must not reset the grant date: the seat keeps its original
// sign-in and expiry. A seat with none recorded stays unknown; the record's
// creation time is the login file's modification time, rewritten by every
// refresh, so it must never stand in for the sign-in.
func TestRefreshClaudePreservesLoginGrantDates(t *testing.T) {
	auth := refreshClaudeFixtureAuth()
	updated, err := RefreshClaude(context.Background(), nil, auth, nil, refreshClaudeExchange(&claudeauth.ClaudeTokenData{
		AccessToken: "new-access", RefreshToken: "new-refresh",
		Expire: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC).Format(time.RFC3339),
	}))
	if err != nil {
		t.Fatalf("RefreshClaude() error = %v", err)
	}
	if got, _ := updated.Metadata["login_granted_at"].(string); got != "" {
		t.Fatalf("login_granted_at = %v, want none recorded: a refresh invents no sign-in", got)
	}
	if got, _ := updated.Metadata["login_expires_at"].(string); got != "" {
		t.Fatalf("login_expires_at = %v, want none recorded: a refresh invents no expiry", got)
	}
	if updated.Metadata["access_token"] != "new-access" {
		t.Fatalf("refresh did not rotate the access token: %v", updated.Metadata["access_token"])
	}

	// A second refresh, even one reporting a fresh refresh lifetime, keeps them.
	updated2, err := RefreshClaude(context.Background(), nil, updated, nil, refreshClaudeExchange(&claudeauth.ClaudeTokenData{
		AccessToken: "newer-access", RefreshToken: "newer-refresh",
		Expire:                time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC).Format(time.RFC3339),
		RefreshTokenExpiresIn: 2419200,
	}))
	if err != nil {
		t.Fatalf("second RefreshClaude() error = %v", err)
	}
	if got, _ := updated2.Metadata["login_granted_at"].(string); got != "" {
		t.Fatalf("second refresh invented login_granted_at = %v", got)
	}
	if got, _ := updated2.Metadata["login_expires_at"].(string); got != "" {
		t.Fatalf("second refresh invented login_expires_at = %v", got)
	}

	// Recorded grant dates survive every later refresh untouched.
	recorded := refreshClaudeFixtureAuth()
	recorded.Metadata["login_granted_at"] = "2026-11-24T09:00:00Z"
	recorded.Metadata["login_expires_at"] = "2026-12-22T09:00:00Z"
	kept, err := RefreshClaude(context.Background(), nil, recorded, nil, refreshClaudeExchange(&claudeauth.ClaudeTokenData{
		AccessToken: "newer-access", RefreshToken: "newer-refresh",
		Expire:                time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC).Format(time.RFC3339),
		RefreshTokenExpiresIn: 2419200,
	}))
	if err != nil {
		t.Fatalf("RefreshClaude() error = %v", err)
	}
	if got := kept.Metadata["login_granted_at"]; got != "2026-11-24T09:00:00Z" {
		t.Fatalf("refresh moved login_granted_at to %v", got)
	}
	if got := kept.Metadata["login_expires_at"]; got != "2026-12-22T09:00:00Z" {
		t.Fatalf("refresh moved login_expires_at to %v", got)
	}
}

// A fresh login with an upstream refresh lifetime dates the expiry from the
// grant, not from now.
func TestRefreshClaudeRecordsGrantFromFreshLogin(t *testing.T) {
	auth := &cliproxyauth.Auth{
		ID:       "claude-fresh.json",
		Provider: "claude",
		Metadata: map[string]any{"access_token": "access", "refresh_token": "refresh"},
	}
	granted := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	updated, err := RefreshClaude(context.Background(), nil, auth, nil, refreshClaudeExchange(&claudeauth.ClaudeTokenData{
		AccessToken: "access", RefreshToken: "refresh",
		Expire:                time.Date(2026, 11, 24, 17, 0, 0, 0, time.UTC).Format(time.RFC3339),
		RefreshTokenExpiresIn: 2419200,
		LoginGrantedAt:        granted.Format(time.RFC3339),
		LoginExpiresAt:        granted.Add(28 * 24 * time.Hour).Format(time.RFC3339),
	}))
	if err != nil {
		t.Fatalf("RefreshClaude() error = %v", err)
	}
	if updated.Metadata["login_granted_at"] != granted.Format(time.RFC3339) {
		t.Fatalf("login_granted_at = %v, want the upstream grant time", updated.Metadata["login_granted_at"])
	}
}

func TestRefreshClaudeTrimsRefreshTokenWhitespace(t *testing.T) {
	t.Run("whitespace-only refresh_token falls back to legacy refreshToken", func(t *testing.T) {
		var seenRT string
		auth := &cliproxyauth.Auth{
			ID:       "claude-legacy-fallback",
			Provider: "claude",
			Metadata: map[string]any{
				"refresh_token": " \t\n ",
				"refreshToken":  " legacy-rt ",
			},
		}
		updated, err := RefreshClaude(context.Background(), nil, auth, nil, func(_ context.Context, _ *cliproxyauth.Auth, rt string) (*claudeauth.ClaudeTokenData, error) {
			seenRT = rt
			return &claudeauth.ClaudeTokenData{
				AccessToken:  "new-at",
				RefreshToken: "new-rt",
				Expire:       "2099-01-01T00:00:00Z",
			}, nil
		})
		if err != nil {
			t.Fatalf("RefreshClaude() error = %v", err)
		}
		if seenRT != "legacy-rt" {
			t.Fatalf("exchange refresh token = %q, want %q", seenRT, "legacy-rt")
		}
		if got := updated.Metadata["access_token"]; got != "new-at" {
			t.Fatalf("access_token = %#v, want new-at", got)
		}
	})

	t.Run("whitespace-only refresh tokens do not invoke exchange", func(t *testing.T) {
		called := false
		auth := &cliproxyauth.Auth{
			ID:       "claude-whitespace-only",
			Provider: "claude",
			Metadata: map[string]any{
				"refresh_token": "   ",
				"refreshToken":  "\t",
			},
		}
		_, err := RefreshClaude(context.Background(), nil, auth, nil, func(context.Context, *cliproxyauth.Auth, string) (*claudeauth.ClaudeTokenData, error) {
			called = true
			return nil, errors.New("unexpected exchange call")
		})
		if err != nil {
			t.Fatalf("RefreshClaude() error = %v", err)
		}
		if called {
			t.Fatal("RefreshClaude() invoked exchange for whitespace-only refresh tokens")
		}
	})
}

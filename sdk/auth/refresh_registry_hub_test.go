package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"

	codexauth "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/codex"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

type refusingHub struct{ refreshed bool }

type passingHub struct{}

func (passingHub) Authorize(context.Context, *cliproxyauth.Auth) error { return nil }
func (passingHub) Refresh(ctx context.Context, a *cliproxyauth.Auth, f func(context.Context, *cliproxyauth.Auth) (*cliproxyauth.Auth, error)) (*cliproxyauth.Auth, error) {
	return f(ctx, a)
}

func (h *refusingHub) Authorize(context.Context, *cliproxyauth.Auth) error { return nil }
func (h *refusingHub) Refresh(context.Context, *cliproxyauth.Auth, func(context.Context, *cliproxyauth.Auth) (*cliproxyauth.Auth, error)) (*cliproxyauth.Auth, error) {
	h.refreshed = true
	return nil, errors.New("unexpected")
}

// An authority-held login never refreshes through the SDK entry point (review of PR #104, 15 Dec 2026).
func TestRefreshCredentialRefusesHubAuthorityLogin(t *testing.T) {
	hub := &refusingHub{}
	a := &cliproxyauth.Auth{Provider: "claude", HubAuthority: hub, Metadata: map[string]any{"refresh_token": "fixture-refresh"}}
	res, err := RefreshCredential(context.Background(), nil, a, nil)
	if !errors.Is(err, errHubAuthorityRefresh) || res.Acquired || res.Auth != nil || hub.refreshed {
		t.Fatalf("RefreshCredential = %+v, %v; want errHubAuthorityRefresh and no exchange", res, err)
	}
}

// The public provider helpers refuse an authority-held login outside the authority's callback
// (re-review of PR #104, 15 Dec 2026).
func TestPublicRefreshHelpersRefuseHubAuthorityLogin(t *testing.T) {
	newAuth := func(provider string) *cliproxyauth.Auth {
		return &cliproxyauth.Auth{Provider: provider, HubAuthority: &refusingHub{}, HubAccountID: "acct", HubGeneration: 1,
			Metadata: map[string]any{"refresh_token": "fixture-refresh"}}
	}
	if _, err := RefreshClaude(context.Background(), nil, newAuth("claude"), nil, nil); !errors.Is(err, cliproxyauth.ErrHubRefreshOutsideAuthority) {
		t.Fatalf("RefreshClaude error = %v", err)
	}
	if _, err := RefreshXAI(context.Background(), nil, newAuth("xai"), nil); !errors.Is(err, cliproxyauth.ErrHubRefreshOutsideAuthority) {
		t.Fatalf("RefreshXAI error = %v", err)
	}
	if _, err := RefreshMeta(context.Background(), nil, newAuth("meta"), "dca:fixture", nil); !errors.Is(err, cliproxyauth.ErrHubRefreshOutsideAuthority) {
		t.Fatalf("RefreshMeta error = %v", err)
	}
	svc := NewCodexGrantClient(nil, "", nil)
	if ok, err := RefreshCodexOuter(context.Background(), svc, newAuth("codex"), "fixture-refresh"); ok || !errors.Is(err, cliproxyauth.ErrHubRefreshOutsideAuthority) {
		t.Fatalf("RefreshCodexOuter = %v, %v", ok, err)
	}
	// Inside the authority's own callback the helper proceeds; a pending legacy claim is then refused.
	a := newAuth("codex")
	a.HubAuthority = passingHub{}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(codexauth.ClientID+"\x00"+"fixture-refresh")))
	a.Metadata["codex_refresh_outcomes"] = map[string]any{"outer": map[string]any{"grant_sha256": key, "stage": "sent"}}
	called := false
	_, _, _ = cliproxyauth.RunHubRefresh(context.Background(), a, func(ctx context.Context, b *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
		called = true
		if err := cliproxyauth.HubRefreshAllowed(ctx, b); err != nil {
			t.Fatalf("permission lost inside the authority callback: %v", err)
		}
		if _, err := RefreshCodexOuter(ctx, svc, b, "fixture-refresh"); !errors.Is(err, errHubLegacyCodexClaim) {
			t.Fatalf("legacy claim inside the callback: %v, want errHubLegacyCodexClaim", err)
		}
		return nil, nil
	})
	if !called {
		t.Fatal("authority callback never ran")
	}
}

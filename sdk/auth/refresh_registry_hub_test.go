package auth

import (
	"context"
	"errors"
	"testing"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

type refusingHub struct{ refreshed bool }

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

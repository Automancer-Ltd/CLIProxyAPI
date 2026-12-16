package management

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

// A dashboard key must stop working when it expires, when it is altered, and when
// the management key changes; and the non-HTTP management check must never take one.
func TestDashboardKeyLifecycle(t *testing.T) {
	key := dashboardSigningKey("$2a$10$hashed-management-key", "")
	now := time.Now()
	token, expires, err := issueDashboardKey(key, now)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if !verifyDashboardKey(key, token, now) {
		t.Fatal("a fresh dashboard key was refused")
	}
	if want := now.Add(DashboardKeyLifetime); expires.After(want) || expires.Before(want.Add(-time.Second)) {
		t.Fatalf("expires %v, want about %v", expires, want)
	}
	if verifyDashboardKey(key, token, expires) {
		t.Fatal("an expired dashboard key was accepted")
	}
	tampered := token[:len(DashboardKeyPrefix)] + strings.Repeat("A", 32) + token[strings.LastIndexByte(token, '.'):]
	if verifyDashboardKey(key, tampered, now) {
		t.Fatal("a dashboard key with an altered expiry was accepted")
	}
	if verifyDashboardKey(dashboardSigningKey("$2a$10$rotated-management-key", ""), token, now) {
		t.Fatal("a dashboard key survived a management key change")
	}

	h := &Handler{
		cfg:            &config.Config{RemoteManagement: config.RemoteManagement{SecretKey: "$2a$10$hashed-management-key"}},
		failedAttempts: make(map[string]*attemptInfo),
	}
	if allowed, status, _ := h.AuthenticateManagementKey("127.0.0.1", true, token); allowed || status != http.StatusUnauthorized {
		t.Fatalf("AuthenticateManagementKey accepted a dashboard key: allowed=%v status=%d", allowed, status)
	}
}

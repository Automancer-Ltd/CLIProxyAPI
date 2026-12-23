package auth

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/MoeForge/moego/json"
	claudeauth "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/claude"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// A Claude login saved under a bare UUID file name must keep its operator
// settings when the same organization logs in again, and another organization's
// entry for the same email must be left untouched.
func TestManagerLogin_ReloginKeepsBareUUIDClaudeCredentialSettings(t *testing.T) {
	authDir := t.TempDir()
	const email = "user@example.com"
	uuidFileName := "8c3a6f0e-2d1b-4c7a-9e5f-1a2b3c4d5e6f.json"
	otherOrgFileName := claudeauth.CredentialFileName(email, "organization-b", "account-b")
	targetFileName := claudeauth.CredentialFileName(email, "organization-a", "account-a")

	writeCredential := func(name string, fields map[string]any) {
		t.Helper()
		raw, errMarshal := json.Marshal(fields)
		if errMarshal != nil {
			t.Fatalf("marshal %s: %v", name, errMarshal)
		}
		if errWrite := os.WriteFile(filepath.Join(authDir, name), raw, 0o600); errWrite != nil {
			t.Fatalf("write %s: %v", name, errWrite)
		}
	}
	writeCredential(uuidFileName, map[string]any{
		"type":              "claude",
		"email":             email,
		"organization_uuid": "organization-a",
		"account_uuid":      "account-a",
		"access_token":      "old-token",
		"note":              "Maia seat",
		"group":             "gdp-team",
		"pin_only":          true,
		"disabled":          true,
	})
	writeCredential(otherOrgFileName, map[string]any{
		"type":              "claude",
		"email":             email,
		"organization_uuid": "organization-b",
		"account_uuid":      "account-b",
		"access_token":      "other-token",
		"note":              "other organization",
	})
	otherOrgBefore, errReadOther := os.ReadFile(filepath.Join(authDir, otherOrgFileName))
	if errReadOther != nil {
		t.Fatalf("read other organization credential: %v", errReadOther)
	}

	newRecord := &coreauth.Auth{
		ID:       targetFileName,
		FileName: targetFileName,
		Provider: "claude",
		Storage: &claudeauth.ClaudeTokenStorage{
			Type:             "claude",
			Email:            email,
			OrganizationUUID: "organization-a",
			AccountUUID:      "account-a",
			AccessToken:      "new-token",
		},
		Metadata: map[string]any{
			"type":              "claude",
			"email":             email,
			"organization_uuid": "organization-a",
			"account_uuid":      "account-a",
			"access_token":      "new-token",
		},
	}

	store := NewFileTokenStore()
	store.SetBaseDir(authDir)
	mgr := NewManager(store, &dummyAuthenticator{provider: "claude", record: newRecord})

	_, savedPath, errLogin := mgr.Login(context.Background(), "claude", &config.Config{AuthDir: authDir}, nil)
	if errLogin != nil {
		t.Fatalf("Login error: %v", errLogin)
	}
	if want := filepath.Join(authDir, targetFileName); savedPath != want {
		t.Fatalf("savedPath = %s, want %s", savedPath, want)
	}
	if _, errStat := os.Stat(filepath.Join(authDir, uuidFileName)); !os.IsNotExist(errStat) {
		t.Fatalf("bare UUID credential still exists or stat failed: %v", errStat)
	}

	savedRaw, errRead := os.ReadFile(savedPath)
	if errRead != nil {
		t.Fatalf("read migrated credential: %v", errRead)
	}
	var saved map[string]any
	if errUnmarshal := json.Unmarshal(savedRaw, &saved); errUnmarshal != nil {
		t.Fatalf("unmarshal migrated credential: %v", errUnmarshal)
	}
	for key, want := range map[string]any{
		"access_token": "new-token",
		"note":         "Maia seat",
		"group":        "gdp-team",
		"pin_only":     true,
		"disabled":     true,
	} {
		if got := saved[key]; got != want {
			t.Errorf("%s = %#v, want %#v", key, got, want)
		}
	}

	otherOrgAfter, errReadOtherAfter := os.ReadFile(filepath.Join(authDir, otherOrgFileName))
	if errReadOtherAfter != nil {
		t.Fatalf("other organization credential was removed: %v", errReadOtherAfter)
	}
	if string(otherOrgAfter) != string(otherOrgBefore) {
		t.Fatalf("other organization credential changed during re-login")
	}

	entries, errDir := os.ReadDir(authDir)
	if errDir != nil {
		t.Fatalf("read auth dir: %v", errDir)
	}
	var organizationAEntries int
	for _, entry := range entries {
		raw, errEntry := os.ReadFile(filepath.Join(authDir, entry.Name()))
		if errEntry != nil {
			t.Fatalf("read %s: %v", entry.Name(), errEntry)
		}
		var fields map[string]any
		if errUnmarshal := json.Unmarshal(raw, &fields); errUnmarshal != nil {
			t.Fatalf("unmarshal %s: %v", entry.Name(), errUnmarshal)
		}
		if fields["organization_uuid"] == "organization-a" {
			organizationAEntries++
		}
	}
	if organizationAEntries != 1 {
		t.Fatalf("organization-a entries = %d, want 1", organizationAEntries)
	}
}

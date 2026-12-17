package managementasset

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// TestEnsurePinnedInstallsOnlyThePinnedPanel proves the hub writes a downloaded
// panel only when its SHA-256 is the pin, so a changed upstream release (or a
// compromised one) never reaches disk.
func TestEnsurePinnedInstallsOnlyThePinnedPanel(t *testing.T) {
	pinnedPage := []byte("<html>pinned panel</html>")
	served := []byte("<html>new upstream release</html>")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(served)
	}))
	defer server.Close()
	defer SetPinnedPanelForTest(sha256Hex(pinnedPage), server.URL)()

	dir := t.TempDir()
	local := filepath.Join(dir, managementAssetName)
	reviewed := []byte("<html>older reviewed copy</html>")
	if err := os.WriteFile(local, reviewed, 0o644); err != nil {
		t.Fatal(err)
	}
	if EnsurePinnedManagementHTML(t.Context(), dir, "", "") {
		t.Fatal("unpinned download reported as installed")
	}
	if got, _ := os.ReadFile(local); string(got) != string(reviewed) {
		t.Fatalf("unpinned download replaced the local panel: %q", got)
	}
	if _, err := LoadPinnedPanel(local); !errors.Is(err, ErrPanelNotPinned) {
		t.Fatalf("LoadPinnedPanel(unpinned) error = %v, want ErrPanelNotPinned", err)
	}

	served = pinnedPage
	defer SetPinnedPanelForTest(sha256Hex(pinnedPage), server.URL)() // reset the sync throttle
	if !EnsurePinnedManagementHTML(t.Context(), dir, "", "") {
		t.Fatal("pinned download not installed")
	}
	data, err := LoadPinnedPanel(local)
	if err != nil || string(data) != string(pinnedPage) {
		t.Fatalf("LoadPinnedPanel() = %q, %v", data, err)
	}
}

func TestResolvePinnedDownloadURL(t *testing.T) {
	want := func(repo string) string {
		return "https://github.com/" + repo + "/releases/download/" + PinnedPanelTag + "/management.html"
	}
	for in, out := range map[string]string{
		"":                                   want("router-for-me/Cli-Proxy-API-Management-Center"),
		"https://github.com/owner/panel.git": want("owner/panel"),
		"https://api.github.com/repos/owner/panel": want("owner/panel"),
		"https://cpamc.router-for.me/":             want("router-for-me/Cli-Proxy-API-Management-Center"),
		config.DefaultPanelGitHubRepository + "/":  want("router-for-me/Cli-Proxy-API-Management-Center"),
	} {
		if got := resolvePinnedDownloadURL(in); got != out {
			t.Errorf("resolvePinnedDownloadURL(%q) = %q, want %q", in, got, out)
		}
	}
}

func TestAutoUpdateSkipReason(t *testing.T) {
	tests := []struct {
		name       string
		cfg        *config.Config
		wantReason string
		wantSkip   bool
	}{
		{
			name:       "nil config",
			cfg:        nil,
			wantReason: "config not yet available",
			wantSkip:   true,
		},
		{
			name: "cluster mode",
			cfg: &config.Config{
				Home: config.HomeConfig{Enabled: true},
			},
			wantReason: "cluster mode enabled",
			wantSkip:   true,
		},
		{
			name: "control panel disabled",
			cfg: &config.Config{
				RemoteManagement: config.RemoteManagement{DisableControlPanel: true},
			},
			wantReason: "control panel disabled",
			wantSkip:   true,
		},
		{
			name: "auto update disabled",
			cfg: &config.Config{
				RemoteManagement: config.RemoteManagement{DisableAutoUpdatePanel: true},
			},
			wantReason: "disable-auto-update-panel is enabled",
			wantSkip:   true,
		},
		{
			name:       "enabled",
			cfg:        &config.Config{},
			wantReason: "",
			wantSkip:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotReason, gotSkip := autoUpdateSkipReason(tt.cfg)
			if gotReason != tt.wantReason || gotSkip != tt.wantSkip {
				t.Fatalf("autoUpdateSkipReason() = (%q, %t), want (%q, %t)", gotReason, gotSkip, tt.wantReason, tt.wantSkip)
			}
		})
	}
}

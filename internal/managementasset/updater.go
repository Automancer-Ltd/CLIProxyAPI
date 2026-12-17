package managementasset

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/httpfetch"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/singleflight"
)

const (
	managementAssetName       = "management.html"
	httpUserAgent             = "CLIProxyAPI-management-updater"
	managementSyncMinInterval = 30 * time.Second
	updateCheckInterval       = 3 * time.Hour
	maxAssetDownloadSize      = 50 << 20 // 50 MB safety limit for management asset downloads
)

// PinnedPanelTag and PinnedPanelSHA256 name the one reviewed release of the
// upstream management panel this hub serves. The panel runs with the full
// management key, which can download every stored credential, so a new upstream
// release reaches the hub only when a pull request moves this pin
// (docs/estate-hub.md, "Management panel pin").
const (
	PinnedPanelTag    = "v1.29.8"
	PinnedPanelSHA256 = "23a5c358055c0b9b7b1e80111d9e41c12de9aaa6017de4d0ecbccfb5c8ba8a56"
)

// ErrPanelNotPinned reports a management.html whose SHA-256 is not the pin.
var ErrPanelNotPinned = errors.New("management panel is not the pinned release")

var (
	pinnedSHA256      = PinnedPanelSHA256
	pinnedDownloadURL = "" // empty: the pinned tag in the configured repository
)

// ManagementFileName exposes the control panel asset filename.
const ManagementFileName = managementAssetName

var (
	lastUpdateCheckMu   sync.Mutex
	lastUpdateCheckTime time.Time
	currentConfigPtr    atomic.Pointer[config.Config]
	schedulerOnce       sync.Once
	schedulerConfigPath atomic.Value
	sfGroup             singleflight.Group
)

// SetCurrentConfig stores the latest configuration snapshot for management asset decisions.
func SetCurrentConfig(cfg *config.Config) {
	if cfg == nil {
		currentConfigPtr.Store(nil)
		return
	}
	currentConfigPtr.Store(cfg)
}

// StartAutoUpdater launches a background goroutine that periodically puts the pinned management panel back if it is missing or changed.
// It respects the disable-control-panel flag on every iteration and supports hot-reloaded configurations.
func StartAutoUpdater(ctx context.Context, configFilePath string) {
	configFilePath = strings.TrimSpace(configFilePath)
	if configFilePath == "" {
		log.Debug("management asset auto-updater skipped: empty config path")
		return
	}

	schedulerConfigPath.Store(configFilePath)

	schedulerOnce.Do(func() {
		go runAutoUpdater(ctx)
	})
}

func runAutoUpdater(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}

	ticker := time.NewTicker(updateCheckInterval)
	defer ticker.Stop()

	runOnce := func() {
		cfg := currentConfigPtr.Load()
		if reason, skip := autoUpdateSkipReason(cfg); skip {
			log.Debugf("management asset auto-updater skipped: %s", reason)
			return
		}

		configPath, _ := schedulerConfigPath.Load().(string)
		staticDir := StaticDir(configPath)
		EnsurePinnedManagementHTML(ctx, staticDir, cfg.ProxyURL, cfg.RemoteManagement.PanelGitHubRepository)
	}

	runOnce()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runOnce()
		}
	}
}

func autoUpdateSkipReason(cfg *config.Config) (string, bool) {
	if cfg == nil {
		return "config not yet available", true
	}
	if cfg.Home.Enabled {
		return "cluster mode enabled", true
	}
	if cfg.RemoteManagement.DisableControlPanel {
		return "control panel disabled", true
	}
	if cfg.RemoteManagement.DisableAutoUpdatePanel {
		return "disable-auto-update-panel is enabled", true
	}
	return "", false
}

func newHTTPClient(proxyURL string) *http.Client {
	client := &http.Client{Timeout: 15 * time.Second}

	sdkCfg := &sdkconfig.SDKConfig{ProxyURL: strings.TrimSpace(proxyURL)}
	util.SetProxy(sdkCfg, client)

	return client
}

// StaticDir resolves the directory that stores the management control panel asset.
func StaticDir(configFilePath string) string {
	if override := strings.TrimSpace(os.Getenv("MANAGEMENT_STATIC_PATH")); override != "" {
		cleaned := filepath.Clean(override)
		if strings.EqualFold(filepath.Base(cleaned), managementAssetName) {
			return filepath.Dir(cleaned)
		}
		return cleaned
	}

	if writable := util.WritablePath(); writable != "" {
		return filepath.Join(writable, "static")
	}

	configFilePath = strings.TrimSpace(configFilePath)
	if configFilePath == "" {
		return ""
	}

	base := filepath.Dir(configFilePath)
	fileInfo, err := os.Stat(configFilePath)
	if err == nil {
		if fileInfo.IsDir() {
			base = configFilePath
		}
	}

	return filepath.Join(base, "static")
}

// FilePath resolves the absolute path to the management control panel asset.
func FilePath(configFilePath string) string {
	if override := strings.TrimSpace(os.Getenv("MANAGEMENT_STATIC_PATH")); override != "" {
		cleaned := filepath.Clean(override)
		if strings.EqualFold(filepath.Base(cleaned), managementAssetName) {
			return cleaned
		}
		return filepath.Join(cleaned, ManagementFileName)
	}

	dir := StaticDir(configFilePath)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, ManagementFileName)
}

// EnsurePinnedManagementHTML makes the local management.html the pinned panel
// release. It downloads the pinned asset only when the local copy is missing or
// differs, and writes nothing whose SHA-256 differs from the pin. It coalesces
// concurrent attempts and reports whether the local copy matches the pin.
func EnsurePinnedManagementHTML(ctx context.Context, staticDir string, proxyURL string, panelRepository string) bool {
	if ctx == nil {
		ctx = context.Background()
	}

	staticDir = strings.TrimSpace(staticDir)
	if staticDir == "" {
		log.Debug("management asset sync skipped: empty static directory")
		return false
	}
	localPath := filepath.Join(staticDir, managementAssetName)
	if localMatchesPin(localPath) {
		return true
	}

	_, _, _ = sfGroup.Do(localPath, func() (interface{}, error) {
		if localMatchesPin(localPath) {
			return nil, nil
		}

		lastUpdateCheckMu.Lock()
		now := time.Now()
		timeSinceLastAttempt := now.Sub(lastUpdateCheckTime)
		if !lastUpdateCheckTime.IsZero() && timeSinceLastAttempt < managementSyncMinInterval {
			lastUpdateCheckMu.Unlock()
			log.Debugf(
				"management asset sync skipped by throttle: last attempt %v ago (interval %v)",
				timeSinceLastAttempt.Round(time.Second),
				managementSyncMinInterval,
			)
			return nil, nil
		}
		lastUpdateCheckTime = now
		lastUpdateCheckMu.Unlock()

		if errMkdirAll := os.MkdirAll(staticDir, 0o755); errMkdirAll != nil {
			log.WithError(errMkdirAll).Warn("failed to prepare static directory for management asset")
			return nil, nil
		}

		downloadURL := pinnedDownloadURL
		if downloadURL == "" {
			downloadURL = resolvePinnedDownloadURL(panelRepository)
		}
		data, downloadedHash, err := downloadAsset(ctx, newHTTPClient(proxyURL), downloadURL)
		if err != nil {
			log.WithError(err).Warn("failed to download the pinned management panel")
			return nil, nil
		}
		if !strings.EqualFold(downloadedHash, pinnedSHA256) {
			log.Errorf("management panel from %s has sha256 %s, not the pinned %s (%s); the hub keeps it off disk", downloadURL, downloadedHash, pinnedSHA256, PinnedPanelTag)
			return nil, nil
		}

		if err = atomicWriteFile(localPath, data); err != nil {
			log.WithError(err).Warn("failed to write the pinned management panel")
			return nil, nil
		}

		log.Infof("management panel %s installed (sha256=%s)", PinnedPanelTag, downloadedHash)
		return nil, nil
	})

	return localMatchesPin(localPath)
}

// LoadPinnedPanel reads the management panel at path and returns its bytes only
// when their SHA-256 is the pinned one. A different file returns ErrPanelNotPinned.
func LoadPinnedPanel(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, pinnedSHA256) {
		return nil, fmt.Errorf("%w: %s has sha256 %s, want %s (%s)", ErrPanelNotPinned, path, got, pinnedSHA256, PinnedPanelTag)
	}
	return data, nil
}

// SetPinnedPanelForTest replaces the pinned SHA-256 and download URL until the
// returned function restores them. Only tests call it.
func SetPinnedPanelForTest(sha256Hex, downloadURL string) (restore func()) {
	prevHash, prevURL := pinnedSHA256, pinnedDownloadURL
	pinnedSHA256, pinnedDownloadURL = sha256Hex, downloadURL
	lastUpdateCheckMu.Lock()
	lastUpdateCheckTime = time.Time{}
	lastUpdateCheckMu.Unlock()
	return func() {
		pinnedSHA256, pinnedDownloadURL = prevHash, prevURL
		lastUpdateCheckMu.Lock()
		lastUpdateCheckTime = time.Time{}
		lastUpdateCheckMu.Unlock()
	}
}

func localMatchesPin(localPath string) bool {
	localHash, err := fileSHA256(localPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.WithError(err).Debug("failed to read local management asset hash")
		}
		return false
	}
	return strings.EqualFold(localHash, pinnedSHA256)
}

// resolvePinnedDownloadURL returns the pinned release's asset URL in the
// configured repository (a github.com or api.github.com repository URL), or in
// the default repository when the setting names neither.
func resolvePinnedDownloadURL(repo string) string {
	owner, name := "router-for-me", "Cli-Proxy-API-Management-Center"
	if parsed, err := url.Parse(strings.TrimSpace(repo)); err == nil {
		parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		switch strings.ToLower(parsed.Host) {
		case "github.com":
			if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
				owner, name = parts[0], strings.TrimSuffix(parts[1], ".git")
			}
		case "api.github.com":
			if len(parts) >= 3 && parts[0] == "repos" && parts[1] != "" && parts[2] != "" {
				owner, name = parts[1], parts[2]
			}
		}
	}
	return fmt.Sprintf("https://github.com/%s/%s/releases/download/%s/%s", owner, name, PinnedPanelTag, managementAssetName)
}

func downloadAsset(ctx context.Context, client *http.Client, downloadURL string) ([]byte, string, error) {
	if strings.TrimSpace(downloadURL) == "" {
		return nil, "", fmt.Errorf("empty download url")
	}

	data, err := httpfetch.GetBytes(ctx, client, downloadURL, map[string]string{"User-Agent": httpUserAgent}, maxAssetDownloadSize)
	if err != nil {
		return nil, "", fmt.Errorf("download asset: %w", err)
	}

	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:]), nil
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = file.Close()
	}()

	h := sha256.New()
	if _, err = io.Copy(h, file); err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

func atomicWriteFile(path string, data []byte) error {
	tmpFile, err := os.CreateTemp(filepath.Dir(path), "management-*.html")
	if err != nil {
		return err
	}

	tmpName := tmpFile.Name()
	defer func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpName)
	}()

	if _, err = tmpFile.Write(data); err != nil {
		return err
	}

	if err = tmpFile.Chmod(0o644); err != nil {
		return err
	}

	if err = tmpFile.Close(); err != nil {
		return err
	}

	if err = os.Rename(tmpName, path); err != nil {
		return err
	}

	return nil
}

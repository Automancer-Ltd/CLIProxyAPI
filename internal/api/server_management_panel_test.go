package api

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MoeForge/moego/base64"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/managementasset"
)

// TestManagementPanelServesOnlyThePinnedRelease proves /management.html never
// serves a panel other than the pinned release, and confines the one it serves
// with a CSP that allows only its own inline scripts and same-origin requests.
func TestManagementPanelServesOnlyThePinnedRelease(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "test-management-key")
	staticDir := t.TempDir()
	t.Setenv("MANAGEMENT_STATIC_PATH", staticDir)
	pinned := []byte(`<html><script type="module" crossorigin>app()</script><script>boot()</script></html>`)
	sum := sha256.Sum256(pinned)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html>unreviewed upstream release</html>"))
	}))
	defer upstream.Close()
	defer managementasset.SetPinnedPanelForTest(hex.EncodeToString(sum[:]), upstream.URL)()

	server := newTestServer(t)
	get := func() *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		server.engine.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/management.html", nil))
		return rr
	}
	panelPath := filepath.Join(staticDir, "management.html")

	if err := os.WriteFile(panelPath, []byte("<html>unreviewed</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	rr := get()
	if rr.Code != http.StatusServiceUnavailable || strings.Contains(rr.Body.String(), "unreviewed</html>") {
		t.Fatalf("unpinned panel: status %d body %q, want 503 without the file", rr.Code, rr.Body.String())
	}

	if err := os.WriteFile(panelPath, pinned, 0o644); err != nil {
		t.Fatal(err)
	}
	rr = get()
	if rr.Code != http.StatusOK || rr.Body.String() != string(pinned) {
		t.Fatalf("pinned panel: status %d body %q", rr.Code, rr.Body.String())
	}
	csp := rr.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "connect-src 'self'", "frame-ancestors 'none'", "base-uri 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("Content-Security-Policy %q lacks %q", csp, want)
		}
	}
	if got := strings.Count(csp, "'sha256-"); got != 2 {
		t.Errorf("Content-Security-Policy allows %d script hashes, want the page's 2: %q", got, csp)
	}
	if strings.Contains(csp, "unsafe-eval") || strings.Contains(csp, "script-src 'self'") {
		t.Errorf("Content-Security-Policy %q allows scripts beyond the page's own", csp)
	}
}

// TestInlineScriptSourcesKeepsOffsetsWithNonASCII guards the browser's view of
// the panel's script: text before it whose lowercase has a different UTF-8
// length (the Kelvin sign) must not shift the hashed bytes.
func TestInlineScriptSourcesKeepsOffsetsWithNonASCII(t *testing.T) {
	body := "run()"
	sum := sha256.Sum256([]byte(body))
	want := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	page := []byte("<html><title>\u212a\u212a\u212a</title><SCRIPT type=\"module\">" + body + "</Script></html>")
	if got := inlineScriptSources(page); got != want {
		t.Fatalf("inlineScriptSources() = %s, want %s", got, want)
	}
}

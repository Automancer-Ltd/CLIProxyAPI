package api

import (
	"bytes"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/regexp"
)

// The dashboard keeps the management key in the browser, so its policy must let
// the page's own script run and nothing else. A second script block or an inline
// event handler would be refused by the browser and leave the page dead.
func TestHubDashboardContentSecurityPolicy(t *testing.T) {
	if n := bytes.Count(hubDashboardHTML, []byte("<script")); n != 1 {
		t.Fatalf("hub dashboard has %d script blocks; the policy allows exactly one", n)
	}
	if handler := regexp.MustCompile(`(?i)<[^>]+\son[a-z]+\s*=`).Find(hubDashboardHTML); handler != nil {
		t.Fatalf("hub dashboard has an inline event handler the policy blocks: %s", handler)
	}
	start := bytes.Index(hubDashboardHTML, []byte("<script>")) + len("<script>")
	end := start + bytes.Index(hubDashboardHTML[start:], []byte("</script>"))
	sum := sha256.Sum256(hubDashboardHTML[start:end])
	wantScript := "script-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "';"

	t.Setenv("MANAGEMENT_PASSWORD", "")
	s := newTestServerWithOptions(t, WithLocalManagementPassword("local-test"))
	cfg := s.cfg.CloneForRuntime()
	cfg.RemoteManagement.SecretKey = "configured-secret"
	s.mgmt.SetConfig(cfg)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/hub", nil)
	req.RemoteAddr = "127.0.0.1:9000"
	s.engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /hub status = %d, want 200", rec.Code)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none';", wantScript, "connect-src 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("Content-Security-Policy %q lacks %q", csp, want)
		}
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options = %q, want DENY", got)
	}
}

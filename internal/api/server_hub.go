package api

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"net/http"

	"github.com/MoeForge/moego/base64"
	"github.com/gin-gonic/gin"
)

//go:embed hub_dashboard.html
var hubDashboardHTML []byte

// hubDashboardCSP is the page's Content-Security-Policy. The browser keeps the
// management key, which can read and replace every stored credential, so only
// the page's own inline script may run (allowed by its hash), the page may talk
// only to this hub, and no other site may frame it.
var hubDashboardCSP = buildHubDashboardCSP(hubDashboardHTML)

// buildHubDashboardCSP hashes the page's single inline script. Any other script,
// injected or edited in without updating the page, is refused by the browser.
func buildHubDashboardCSP(page []byte) string {
	script := "'none'"
	if start := bytes.Index(page, []byte("<script>")); start >= 0 {
		body := page[start+len("<script>"):]
		if end := bytes.Index(body, []byte("</script>")); end >= 0 {
			sum := sha256.Sum256(body[:end])
			script = "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
		}
	}
	return "default-src 'none'; script-src " + script +
		"; style-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'" +
		"; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
}

// serveHubDashboard serves the hub dashboard (docs/estate-hub.md). The page holds
// no data: it reads the v8 management API with the key the user enters.
func (s *Server) serveHubDashboard(c *gin.Context) {
	if !s.managementAvailable(c) {
		return
	}
	if cfg := s.getConfig(); cfg.RemoteManagement.DisableControlPanel {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.Header("Cache-Control", "no-cache")
	c.Header("Content-Security-Policy", hubDashboardCSP)
	c.Header("X-Frame-Options", "DENY")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Referrer-Policy", "no-referrer")
	c.Data(http.StatusOK, "text/html; charset=utf-8", hubDashboardHTML)
}

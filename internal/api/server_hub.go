package api

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"net/http"
	"strings"
	"sync"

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
	return "default-src 'none'; script-src " + inlineScriptSources(page) +
		"; style-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'" +
		"; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
}

// managementPanelCSP confines the pinned upstream panel, which holds the full
// management key: only its own inline scripts run (by hash), it may fetch and
// open sockets only to this hub, it loads nothing from other sites, and no
// other site may frame it. The policy is built once per panel release.
func managementPanelCSP(page []byte) string {
	sum := sha256.Sum256(page)
	key := string(sum[:])
	if csp, ok := managementPanelCSPCache.Load(key); ok {
		return csp.(string)
	}
	csp := "default-src 'none'; script-src " + inlineScriptSources(page) +
		"; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:" +
		"; connect-src 'self'; worker-src 'self' blob:; manifest-src 'self'" +
		"; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	managementPanelCSPCache.Store(key, csp)
	return csp
}

var managementPanelCSPCache sync.Map

// inlineScriptSources returns the CSP sources allowing exactly the page's inline
// scripts, as 'sha256-...' hashes, or 'none' when it has none. Scripts with a
// src attribute are not allowed: the pages served here load no script files.
func inlineScriptSources(page []byte) string {
	// Lower only ASCII letters so offsets in lower match offsets in page
	// (bytes.ToLower can change the length of some UTF-8 sequences).
	lower := make([]byte, len(page))
	for i, ch := range page {
		if 'A' <= ch && ch <= 'Z' {
			ch += 'a' - 'A'
		}
		lower[i] = ch
	}
	var sources []string
	for pos := 0; ; {
		open := bytes.Index(lower[pos:], []byte("<script"))
		if open < 0 {
			break
		}
		open += pos
		tagEnd := bytes.IndexByte(lower[open:], '>')
		if tagEnd < 0 {
			break
		}
		bodyStart := open + tagEnd + 1
		closeAt := bytes.Index(lower[bodyStart:], []byte("</script"))
		if closeAt < 0 {
			break
		}
		bodyEnd := bodyStart + closeAt
		if !bytes.Contains(lower[open:bodyStart], []byte(" src=")) {
			sum := sha256.Sum256(page[bodyStart:bodyEnd])
			sources = append(sources, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
		}
		pos = bodyEnd + len("</script")
	}
	if len(sources) == 0 {
		return "'none'"
	}
	return strings.Join(sources, " ")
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

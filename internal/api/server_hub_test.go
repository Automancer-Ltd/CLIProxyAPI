package api

import (
	"bytes"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/regexp"
	"golang.org/x/crypto/bcrypt"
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
	for _, want := range []string{"requires_sign_in", "renewal_state", "access_token_expires_at", "Renew by ", "Sign in needed", "quota_observed_at"} {
		if !bytes.Contains(hubDashboardHTML, []byte(want)) {
			t.Errorf("hub dashboard HTML missing renewal/timestamp marker %q", want)
		}
	}
}

// The dashboard trades the management key for a dashboard key and keeps only that.
// Sweep every registered management route: the dashboard key must reach the four
// calls the page makes and nothing else, so a new upstream route cannot open to it.
func TestHubDashboardKeyReachesOnlyDashboardCalls(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "")
	s := newTestServerWithOptions(t, WithLocalManagementPassword("local-test"))
	hash, err := bcrypt.GenerateFromPassword([]byte("configured-secret"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	cfg := s.cfg.CloneForRuntime()
	cfg.RemoteManagement.SecretKey = string(hash)
	s.mgmt.SetConfig(cfg)

	call := func(method, path, key, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:9000"
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		s.engine.ServeHTTP(rec, req)
		return rec
	}

	rec := call(http.MethodPost, "/v8/management/dashboard/key", "configured-secret", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("trading the management key: status %d, body %s", rec.Code, rec.Body)
	}
	var issued struct {
		Key       string `json:"key"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &issued); err != nil || !strings.HasPrefix(issued.Key, "cpad1.") {
		t.Fatalf("dashboard key response %s (%v)", rec.Body, err)
	}

	param := regexp.MustCompile(`[:*][^/]+`)
	reachable, total := []string{}, 0
	for _, route := range s.engine.Routes() {
		if !strings.HasPrefix(route.Path, "/v0/management") && !strings.HasPrefix(route.Path, "/v8/management") {
			continue
		}
		if strings.HasSuffix(route.Path, "/oauth/callback") || strings.HasSuffix(route.Path, "/oauth-callback") {
			continue // provider redirects land here; they carry no key at all
		}
		total++
		rec := call(route.Method, param.ReplaceAllString(route.Path, "x"), issued.Key, `{}`)
		if rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), "a dashboard key can only") {
			continue
		}
		if rec.Code == http.StatusUnauthorized {
			t.Fatalf("%s %s refused the dashboard key as invalid: %s", route.Method, route.Path, rec.Body)
		}
		reachable = append(reachable, route.Method+" "+route.Path)
	}
	sort.Strings(reachable)
	want := []string{
		"GET /v8/management/credentials/usage",
		"PATCH /v8/management/credentials/fields",
		"PATCH /v8/management/credentials/status",
		"POST /v8/management/dashboard/key",
	}
	if strings.Join(reachable, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the dashboard key reaches:\n%s\nwant only:\n%s", strings.Join(reachable, "\n"), strings.Join(want, "\n"))
	}
	t.Logf("management key reaches %d management routes; dashboard key reaches %d", total, len(reachable))

	// Plugin management routes are served by a fallback with no route pattern, which
	// matches no dashboard call (404 here: the test server loads no plugins).
	if rec := call(http.MethodGet, "/v0/management/plugin-ui/settings", issued.Key, ""); rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
		t.Fatalf("plugin management fallback: status %d, want 403 or 404", rec.Code)
	}
	// Only the page's own fields: not a proxy, priority, pin or paid-credit switch.
	for _, body := range []string{
		`{"name":"a.json","proxy_url":"http://127.0.0.1:1"}`,
		`{"name":"a.json","allow_credits":true}`,
		`{"name":"a.json","hold_until":null,"priority":9}`,
	} {
		if rec := call(http.MethodPatch, "/v8/management/credentials/fields", issued.Key, body); rec.Code != http.StatusForbidden {
			t.Fatalf("PATCH fields %s: status %d, want 403", body, rec.Code)
		}
	}
	// An allowed call passes the gate and reaches the handler, which finds no such account.
	if rec := call(http.MethodPatch, "/v8/management/credentials/fields", issued.Key, `{"name":"missing.json","hold_until":null}`); rec.Code != http.StatusNotFound {
		t.Fatalf("PATCH fields hold_until: status %d %s, want 404 from the handler", rec.Code, rec.Body)
	}
	// The key renews itself, and changing the management key signs every dashboard out.
	if rec := call(http.MethodPost, "/v8/management/dashboard/key", issued.Key, ""); rec.Code != http.StatusOK {
		t.Fatalf("renewing the dashboard key: status %d", rec.Code)
	}
	rotated, _ := bcrypt.GenerateFromPassword([]byte("rotated-secret"), bcrypt.MinCost)
	cfg = s.cfg.CloneForRuntime()
	cfg.RemoteManagement.SecretKey = string(rotated)
	s.mgmt.SetConfig(cfg)
	if rec := call(http.MethodGet, "/v8/management/credentials/usage", issued.Key, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("after a management key change: status %d, want 401", rec.Code)
	}
}

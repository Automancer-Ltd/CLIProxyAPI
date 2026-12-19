package management

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// api-call replaces $TOKEN$ with a stored credential (t40908). Without limits, anyone holding
// the management key could have the hub send an account's token to a host they own, or use it
// at the provider to mint a credential of their own (an API key, a service-account key, an SSH
// key), and keep that after the management key is rotated. The token is therefore substituted
// only:
//   - over HTTPS, to one of the calls the stock panel and the estate's usage door make for that
//     provider (apiCallTokenRoutes: exact host, path prefix); a config API-key credential may
//     also call any path on its own base_url host or its provider's hosts, since that key is
//     in the config already;
//   - into a credential header (apiCallTokenHeaders), which services read and do not store;
//     a body or another header could be saved by the provider and read back elsewhere;
//   - with no redirect to another host and no Host header naming a different host.
//
// Add a route here only for a call the panel or the usage door actually makes, and never one
// that creates a key or a login.

type apiCallTokenRoute struct {
	host   string
	prefix string // path prefix; "" allows any path on host
	suffix string // optional path suffix, for a prefix that holds an id
}

var (
	cloudCodeRoutes = []apiCallTokenRoute{
		{host: "cloudcode-pa.googleapis.com", prefix: "/v1internal:"},
		{host: "daily-cloudcode-pa.googleapis.com", prefix: "/v1internal:"},
		{host: "daily-cloudcode-pa.sandbox.googleapis.com", prefix: "/v1internal:"},
		{host: "autopush-cloudcode-pa.sandbox.googleapis.com", prefix: "/v1internal:"},
		{host: "regional-cloudcode-pa.googleapis.com", prefix: "/v1internal:"},
		{host: "generativelanguage.googleapis.com", prefix: "/v1"},
	}
	generativeLanguageRoutes = []apiCallTokenRoute{
		{host: "generativelanguage.googleapis.com", prefix: "/v1"},
	}
)

// apiCallTokenRoutes lists, per provider, where its token may be sent.
var apiCallTokenRoutes = map[string][]apiCallTokenRoute{
	"claude": {
		{host: "api.anthropic.com", prefix: "/api/oauth/usage"},
		{host: "api.anthropic.com", prefix: "/api/oauth/profile"},
		{host: "api.anthropic.com", prefix: "/api/organizations/", suffix: "/reset_rate_limits"},
	},
	"codex": {
		{host: "chatgpt.com", prefix: "/backend-api/wham/"},
		{host: "chatgpt.com", prefix: "/backend-api/subscriptions"},
		{host: "chatgpt.com", prefix: "/backend-api/settings/account_user_setting"},
	},
	"antigravity":         cloudCodeRoutes,
	"gemini-cli":          cloudCodeRoutes,
	"google-ultra":        cloudCodeRoutes,
	"gemini":              generativeLanguageRoutes,
	"gemini-interactions": generativeLanguageRoutes,
	"aistudio":            generativeLanguageRoutes,
	"xai": {
		{host: "api.x.ai", prefix: "/v1/"},
		{host: "cli-chat-proxy.grok.com", prefix: "/v1/"},
	},
	"kimi": {
		{host: "api.kimi.com", prefix: "/coding/v1/"},
		{host: "api.kimi.ai", prefix: "/coding/v1/"},
	},
	"copilot": {
		{host: "api.github.com", prefix: "/copilot_internal/"},
		{host: "api.githubcopilot.com"},
		{host: "api.individual.githubcopilot.com"},
		{host: "api.business.githubcopilot.com"},
	},
	"devin": {
		{host: "server.codeium.com", prefix: "/exa.seat_management_pb.SeatManagementService/"},
	},
	"meta": {
		{host: "api.meta.ai", prefix: "/v1/"},
	},
}

// apiCallTokenHeaders are the request headers $TOKEN$ may appear in.
var apiCallTokenHeaders = map[string]bool{
	"authorization":  true,
	"x-api-key":      true,
	"x-goog-api-key": true,
	"api-key":        true,
}

// apiCallBodyTokenProviders take the token in the request body: Devin's seat check reads its
// API key from the JSON body, as the stock panel sends it.
var apiCallBodyTokenProviders = map[string]bool{"devin": true}

// apiCallMarkerHeader is set on every request api-call sends, after the caller's headers, so a
// call the hub makes to itself is never taken for a caller on its own host.
const apiCallMarkerHeader = "X-Cpa-Management-Api-Call"

// apiCallTokenToLoopbackForTest lets the package's tests send $TOKEN$ to their own httptest
// servers on 127.0.0.1. It is set only by TestMain; a running hub never sets it.
var apiCallTokenToLoopbackForTest bool

var errAPICallTokenScope = errors.New("$TOKEN$ is only sent over https to the provider calls the management panel makes, in an Authorization, X-Api-Key, X-Goog-Api-Key or Api-Key header")

// apiCallTokenTargetAllowed reports whether auth's token may be sent to target.
func apiCallTokenTargetAllowed(auth *coreauth.Auth, target *url.URL) bool {
	host := normalizeAPICallHost(target.Hostname())
	if auth == nil || host == "" || net.ParseIP(host) != nil || !strings.EqualFold(target.Scheme, "https") {
		return false
	}
	routes := apiCallTokenRoutes[strings.ToLower(strings.TrimSpace(auth.Provider))]
	if auth.AuthSourceKind() == coreauth.AuthSourceConfig {
		if auth.Attributes != nil {
			if base, err := url.Parse(strings.TrimSpace(auth.Attributes["base_url"])); err == nil && base.Hostname() != "" &&
				normalizeAPICallHost(base.Hostname()) == host {
				return true
			}
		}
		for _, route := range routes {
			if host == route.host {
				return true
			}
		}
	}
	p := target.Path
	if p == "" {
		p = "/"
	}
	// No dot segments: "/copilot_internal/../user/keys" must not pass as /copilot_internal/.
	if cleaned := path.Clean(p); cleaned != strings.TrimSuffix(p, "/") && cleaned != p {
		return false
	}
	for _, route := range routes {
		if host == route.host && strings.HasPrefix(p, route.prefix) && strings.HasSuffix(p, route.suffix) {
			return true
		}
	}
	return false
}

func normalizeAPICallHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}

// checkAPICallTokenScope refuses a request that would send auth's token anywhere but its own
// provider's known calls. headers and data are the caller's, before substitution.
func checkAPICallTokenScope(auth *coreauth.Auth, target *url.URL, headers map[string]string, data string) error {
	inHeader, inBody := false, strings.Contains(data, "$TOKEN$")
	for key, value := range headers {
		if !strings.Contains(value, "$TOKEN$") {
			continue
		}
		if !apiCallTokenHeaders[strings.ToLower(strings.TrimSpace(key))] {
			return errAPICallTokenScope
		}
		inHeader = true
	}
	if !inHeader && !inBody {
		return nil
	}
	if auth == nil {
		// The existing lookup reports the missing credential.
		return nil
	}
	if apiCallTokenToLoopbackForTest {
		if ip := net.ParseIP(target.Hostname()); ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	if !apiCallTokenTargetAllowed(auth, target) {
		return errAPICallTokenScope
	}
	for key, value := range headers {
		if strings.EqualFold(strings.TrimSpace(key), "host") && normalizeAPICallHost(hostWithoutPort(value)) != normalizeAPICallHost(target.Hostname()) {
			return errAPICallTokenScope
		}
	}
	if inBody && !apiCallBodyTokenProviders[strings.ToLower(strings.TrimSpace(auth.Provider))] {
		return errAPICallTokenScope
	}
	return nil
}

func hostWithoutPort(hostport string) string {
	hostport = strings.TrimSpace(hostport)
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		return host
	}
	return hostport
}

// sameHostRedirectsOnly stops a request that carries a token from following a redirect to
// another host; the caller gets the redirect response itself.
func sameHostRedirectsOnly(req *http.Request, via []*http.Request) error {
	if len(via) == 0 {
		return nil
	}
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if !strings.EqualFold(req.URL.Scheme, "https") || normalizeAPICallHost(req.URL.Hostname()) != normalizeAPICallHost(via[0].URL.Hostname()) {
		return http.ErrUseLastResponse
	}
	return nil
}

// isLoopbackClient reports a caller on the hub's own host: a loopback connection that no proxy
// forwarded and that api-call did not make. Tailscale serve on m6 connects from 127.0.0.1 and
// adds X-Forwarded-For, so a tailnet caller is never local, even on a hub whose
// trusted-proxies list is empty.
func isLoopbackClient(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	for _, header := range []string{"X-Forwarded-For", "X-Real-IP", "Forwarded", "Tailscale-User-Login", apiCallMarkerHeader} {
		if len(c.Request.Header.Values(header)) > 0 {
			return false
		}
	}
	peer := net.ParseIP(hostWithoutPort(c.Request.RemoteAddr))
	ip := net.ParseIP(strings.TrimSpace(c.ClientIP()))
	return peer != nil && peer.IsLoopback() && ip != nil && ip.IsLoopback()
}

// credentialFieldSteersToken reports a credential field whose change would send the account's
// tokens somewhere else: its provider type, or an endpoint, URL or host it is sent to. A
// management caller may not set one through the fields patch; edit the file on the host.
func credentialFieldSteersToken(key string) bool {
	for _, part := range strings.Split(key, ".") {
		part = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(part)), "-", "_")
		switch part {
		case "proxy_url":
			// A proxy sees only the TLS tunnel to the provider.
			continue
		case "type", "provider", "domain", "host", "issuer", "server", "openapi", "location", "region",
			coreauth.AttributeSource, coreauth.AttributeSourceBackend, coreauth.AttributeRuntimeOnly:
			return true
		}
		singular := strings.TrimSuffix(part, "s")
		for _, suffix := range []string{"url", "uri", "endpoint", "_base", "_host", "_domain", "_location", "_region"} {
			if strings.HasSuffix(singular, suffix) {
				return true
			}
		}
	}
	return false
}

// credentialPatchSteersToken reports whether any field in a fields patch, or any key nested in
// a patched object value, would redirect the credential's tokens.
func credentialPatchSteersToken(fields map[string]any) (string, bool) {
	for key, value := range fields {
		if credentialFieldSteersToken(key) {
			return key, true
		}
		if nested, ok := value.(map[string]any); ok {
			if inner, steers := credentialPatchSteersToken(nested); steers {
				return key + "." + inner, true
			}
		}
		if list, ok := value.([]any); ok {
			for _, item := range list {
				if nested, okItem := item.(map[string]any); okItem {
					if inner, steers := credentialPatchSteersToken(nested); steers {
						return key + "." + inner, true
					}
				}
			}
		}
	}
	return "", false
}

package management

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/json"
	"github.com/gin-gonic/gin"
)

// Dashboard keys (docs/estate-hub.md, "Dashboard keys") let the /hub page work without
// keeping the management key in the browser. The management key can download every
// stored credential and rewrite the config; a dashboard key reaches only the calls the
// page makes: read allowances, and hold, release, disable, enable, rename or regroup an
// account. The page trades the management key for one when it is entered and keeps
// only the dashboard key.
//
// A dashboard key is "cpad1.<payload>.<mac>": the payload is its expiry and a random
// nonce, and the MAC is HMAC-SHA256 under a key derived from the stored (hashed)
// management key. Nothing is stored, keys survive a restart, and changing the
// management key signs every dashboard out.
const (
	DashboardKeyPrefix = "cpad1."
	// DashboardKeyLifetime is how long a dashboard key lasts from its last renewal.
	// The page renews it whenever it opens, so it lapses after 30 days unused.
	DashboardKeyLifetime = 30 * 24 * time.Hour

	dashboardKeyContext   = "cliproxyapi hub dashboard key v1"
	dashboardPayloadBytes = 8 + 16
	dashboardMaxBody      = 64 << 10
)

// dashboardRoutes lists every call a dashboard key may make, by method and route
// pattern, with the JSON fields its body may carry (nil: the body is not read).
// Every other management route refuses a dashboard key.
var dashboardRoutes = map[string][]string{
	http.MethodGet + " /v8/management/credentials/usage":    nil,
	http.MethodPatch + " /v8/management/credentials/fields": {"name", "hold_until", "note", "group"},
	http.MethodPatch + " /v8/management/credentials/status": {"name", "disabled"},
	http.MethodPost + " /v8/management/dashboard/key":       nil,
}

const dashboardScopeRefusal = "a dashboard key can only read allowances and hold, disable, rename or regroup accounts; use the management key"

// dashboardSigningKey derives the MAC key from the configured management key: the
// stored bcrypt hash, or MANAGEMENT_PASSWORD when no key is configured. It returns
// nil when neither is set, and then no dashboard key is issued or accepted.
func dashboardSigningKey(secretHash, envSecret string) []byte {
	material := secretHash
	if material == "" {
		material = envSecret
	}
	if material == "" {
		return nil
	}
	mac := hmac.New(sha256.New, []byte(material))
	mac.Write([]byte(dashboardKeyContext))
	return mac.Sum(nil)
}

func signDashboardKey(key []byte, body string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(body))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// issueDashboardKey returns a new dashboard key that expires DashboardKeyLifetime after now.
func issueDashboardKey(key []byte, now time.Time) (string, time.Time, error) {
	expires := now.Add(DashboardKeyLifetime).Truncate(time.Second)
	payload := make([]byte, dashboardPayloadBytes)
	binary.BigEndian.PutUint64(payload, uint64(expires.Unix()))
	if _, err := rand.Read(payload[8:]); err != nil {
		return "", time.Time{}, err
	}
	body := DashboardKeyPrefix + base64.RawURLEncoding.EncodeToString(payload)
	return body + "." + signDashboardKey(key, body), expires, nil
}

// verifyDashboardKey reports whether token was issued under key and has not expired.
func verifyDashboardKey(key []byte, token string, now time.Time) bool {
	if len(key) == 0 || !strings.HasPrefix(token, DashboardKeyPrefix) {
		return false
	}
	dot := strings.LastIndexByte(token, '.')
	if dot <= len(DashboardKeyPrefix) {
		return false
	}
	body, sig := token[:dot], token[dot+1:]
	if !hmac.Equal([]byte(sig), []byte(signDashboardKey(key, body))) {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(body[len(DashboardKeyPrefix):])
	if err != nil || len(payload) != dashboardPayloadBytes {
		return false
	}
	return now.Unix() < int64(binary.BigEndian.Uint64(payload[:8]))
}

// checkDashboardScope refuses a request a dashboard key may not make. It returns
// 0 when the request is allowed, after restoring any body it read.
func checkDashboardScope(c *gin.Context) (int, string) {
	fields, ok := dashboardRoutes[c.Request.Method+" "+c.FullPath()]
	if !ok {
		return http.StatusForbidden, dashboardScopeRefusal
	}
	if fields == nil {
		return 0, ""
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, dashboardMaxBody+1))
	if err != nil || len(raw) > dashboardMaxBody {
		return http.StatusBadRequest, "invalid request body"
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return http.StatusBadRequest, "invalid request body"
	}
	for name := range body {
		allowed := false
		for _, field := range fields {
			if name == field {
				allowed = true
				break
			}
		}
		if !allowed {
			return http.StatusForbidden, "a dashboard key cannot change " + name + "; use the management key"
		}
	}
	return 0, ""
}

// IssueDashboardKey trades the request's key for a fresh dashboard key. The
// management key gets one when the dashboard signs in; a dashboard key renews itself.
func (h *Handler) IssueDashboardKey(c *gin.Context) {
	snapshot := h.managementAuthSnapshot()
	key := dashboardSigningKey(snapshot.secretHash, h.envSecret)
	if key == nil {
		c.JSON(http.StatusConflict, gin.H{"error": "dashboard keys need a configured management key"})
		return
	}
	token, expires, err := issueDashboardKey(key, time.Now())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not issue a dashboard key"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"key": token, "expires_at": expires.UTC().Format(time.RFC3339)})
}

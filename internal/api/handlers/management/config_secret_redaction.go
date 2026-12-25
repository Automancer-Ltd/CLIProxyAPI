package management

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	sdkpluginstore "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginstore"
	log "github.com/sirupsen/logrus"
	"gopkg.in/yaml.v3"
)

// Keys stored in the config (the hub's client keys and every provider API key) never leave
// the hub through the management API to a remote caller. A caller on the hub's own host
// (isLoopbackClient) still reads and writes them as they are.
//
// A remote caller sees each key as a placeholder: the key's public prefix, if it has one,
// then "redacted-" and 20 hex digits of an HMAC of the key. The placeholder is stable, so a
// remote client can read a list, edit it and write it back: config writes turn a known
// placeholder back into its key. A key may then only travel where it already travelled
// (same section, same upstream origin), and only in the fields that hold keys; a write that
// would send a hidden key anywhere else is refused unless the caller sends the key itself.
// docs/estate-hub.md "Config keys stay on the hub" describes the rules.

const (
	redactedMarker = "redacted-"
	// redactedHexLen is the number of hex digits of the HMAC in a placeholder.
	redactedHexLen = 20
	// minRedactedSecretLen keeps short values out of the redaction: a value this short is not
	// a secret worth hiding, and replacing it everywhere would mangle unrelated output.
	minRedactedSecretLen = 8
	// minHiddenSecretTail is the shortest tail after the last separator that lets a placeholder
	// keep the key's prefix (such as "sk-" or "bl-<lane>-<host>-").
	minHiddenSecretTail = 20

	configSecretPlaceholderContext = "cliproxy-config-secret-placeholder-v1"
	configSecretWriteStateKey      = "management.configSecretWriteState"
)

// configSecretRestoreRoutes are the config writes that turn placeholders back into keys.
// Every other route keeps a placeholder as the literal text it is: api-call above all, which
// would otherwise send a key to any address.
var configSecretRestoreRoutes = map[string]bool{
	"/v0/management/config.yaml":          true,
	"/v0/management/api-keys":             true,
	"/v0/management/gemini-api-key":       true,
	"/v0/management/interactions-api-key": true,
	"/v0/management/claude-api-key":       true,
	"/v0/management/codex-api-key":        true,
	"/v0/management/xai-api-key":          true,
	"/v0/management/meta-api-key":         true,
	"/v0/management/openai-compatibility": true,
	"/v0/management/vertex-api-key":       true,
	"/v8/management/config":               true,
	"/v8/management/config.yaml":          true,
	"/v8/management/config/*path":         true,
}

// placeholderKey signs placeholders. It lives only in this process, so placeholders change
// when the hub restarts; a client that wrote back an old one gets 409 and reads again.
var placeholderKey = func() []byte {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		log.WithError(err).Error("management: cannot create a placeholder key")
	}
	return key
}()

// configSecretField is one stored key and where it is sent.
type configSecretField struct {
	value string
	dest  string
}

// collectConfigSecretFields lists every key held in the config fields that hold keys, with
// the destination each is sent to.
func collectConfigSecretFields(cfg *config.Config) []configSecretField {
	if cfg == nil {
		return nil
	}
	var out []configSecretField
	add := func(value, dest string) {
		value = strings.TrimSpace(value)
		if len(value) >= minRedactedSecretLen {
			out = append(out, configSecretField{value: value, dest: dest})
		}
	}
	addHeaders := func(headers map[string]string, dest string) {
		for name, value := range headers {
			if secretHeaderName(name) {
				add(value, dest)
			}
		}
	}
	globalProxy := cfg.ProxyURL
	for _, key := range cfg.APIKeys {
		add(key, "client")
	}
	for _, key := range cfg.AntigravityKeys {
		add(key, "client")
	}
	add(cfg.RemoteManagement.SecretKey, "management")
	add(cfg.GoogleUltra.ClientSecret, "google-ultra")
	add(cfg.GitHubToken, "github")
	for _, server := range cfg.Codex.LiveMediaRelay.ICEServers {
		dest := "ice|" + strings.Join(server.URLs, ",")
		add(server.Username, dest)
		add(server.Credential, dest)
	}
	for _, entry := range cfg.GeminiKey {
		dest := secretDest("gemini", entry.BaseURL, entry.ProxyURL, globalProxy)
		add(entry.APIKey, dest)
		addHeaders(entry.Headers, dest)
	}
	for _, entry := range cfg.InteractionsKey {
		dest := secretDest("interactions", entry.BaseURL, entry.ProxyURL, globalProxy)
		add(entry.APIKey, dest)
		addHeaders(entry.Headers, dest)
	}
	for _, entry := range cfg.ClaudeKey {
		dest := secretDest("claude", entry.BaseURL, entry.ProxyURL, globalProxy)
		add(entry.APIKey, dest)
		addHeaders(entry.Headers, dest)
	}
	for section, entries := range map[string][]config.CodexKey{"codex": cfg.CodexKey, "xai": cfg.XAIKey, "meta": cfg.MetaKey} {
		for _, entry := range entries {
			dest := secretDest(section, entry.BaseURL, entry.ProxyURL, globalProxy)
			add(entry.APIKey, dest)
			addHeaders(entry.Headers, dest)
		}
	}
	for _, entry := range cfg.VertexCompatAPIKey {
		dest := secretDest("vertex", entry.BaseURL, entry.ProxyURL, globalProxy)
		add(entry.APIKey, dest)
		addHeaders(entry.Headers, dest)
	}
	for _, group := range cfg.OpenAICompatibility {
		// Group headers go out with every entry, through that entry's proxy.
		if len(group.APIKeyEntries) == 0 {
			addHeaders(group.Headers, secretDest("openai-compatibility", group.BaseURL, "", globalProxy))
		}
		for _, entry := range group.APIKeyEntries {
			dest := secretDest("openai-compatibility", group.BaseURL, entry.ProxyURL, globalProxy)
			add(entry.APIKey, dest)
			addHeaders(group.Headers, dest)
		}
	}
	return out
}

// secretHeaderName reports a header that carries a credential.
func secretHeaderName(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, part := range []string{"authorization", "api-key", "api_key", "apikey", "token", "secret", "cookie", "password"} {
		if strings.Contains(name, part) {
			return true
		}
	}
	return false
}

// secretDest names where a key goes: its config section and its upstream URL (scheme, host,
// port and path, since a shared gateway tells tenants apart by path). Over plain http the
// proxy also sees the key, so its origin is part of the destination.
func secretDest(section, baseURL, proxyURL, globalProxy string) string {
	base := urlWithPath(baseURL)
	dest := section + "|" + base
	if strings.HasPrefix(base, "http://") {
		proxy := strings.TrimSpace(proxyURL)
		if proxy == "" {
			proxy = globalProxy
		}
		if origin := urlOrigin(proxy); origin != "" {
			dest += "|via " + origin
		}
	}
	return dest
}

// urlWithPath reduces a URL to its lower-case scheme and host, port, path without a trailing
// slash, and query; an unparsable value is kept whole.
func urlWithPath(raw string) string {
	origin := urlOrigin(raw)
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return origin
	}
	dest := origin + strings.TrimRight(parsed.EscapedPath(), "/")
	if parsed.RawQuery != "" {
		dest += "?" + parsed.RawQuery
	}
	return dest
}

// urlOrigin reduces a URL to its lower-case scheme, host and port; an unparsable value is kept
// whole so that any change to it still counts as a new destination.
func urlOrigin(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return raw
	}
	return strings.ToLower(parsed.Scheme) + "://" + strings.ToLower(parsed.Host)
}

// configSecretRedactor maps the config's keys to their placeholders and back.
type configSecretRedactor struct {
	placeholders map[string]string // key -> placeholder
	keys         map[string]string // placeholder -> key
	ordered      []string          // keys, longest first
}

func newConfigSecretRedactor(fields []configSecretField, signingKey []byte) *configSecretRedactor {
	if len(signingKey) == 0 {
		signingKey = placeholderKey
	}
	r := &configSecretRedactor{placeholders: map[string]string{}, keys: map[string]string{}}
	for _, field := range fields {
		if _, seen := r.placeholders[field.value]; seen {
			continue
		}
		mac := hmac.New(sha256.New, signingKey)
		mac.Write([]byte(configSecretPlaceholderContext))
		mac.Write([]byte{0})
		mac.Write([]byte(field.value))
		placeholder := publicSecretPrefix(field.value) + redactedMarker + hex.EncodeToString(mac.Sum(nil))[:redactedHexLen]
		r.placeholders[field.value] = placeholder
		r.keys[placeholder] = field.value
		r.ordered = append(r.ordered, field.value)
	}
	sort.Slice(r.ordered, func(i, j int) bool { return len(r.ordered[i]) > len(r.ordered[j]) })
	return r
}

// publicSecretPrefix returns the part of a key before its last "-" or "_" when that part is at
// most half the key and the rest is long enough to stay secret, so "bl-<lane>-<host>-<hex>"
// keeps its lane and host and "sk-<random>" keeps "sk-". Other keys show no prefix.
func publicSecretPrefix(secret string) string {
	i := strings.LastIndexAny(secret, "-_")
	if i < 0 {
		return ""
	}
	prefix := secret[:i+1]
	if len(secret)-len(prefix) < minHiddenSecretTail || 2*len(prefix) > len(secret) {
		return ""
	}
	return prefix
}

func (r *configSecretRedactor) empty() bool { return r == nil || len(r.ordered) == 0 }

// redact replaces every occurrence of a key in b with its placeholder, also inside a longer
// string: a key glued to other text (a YAML escaped line break can do that) is still the key.
func (r *configSecretRedactor) redact(b []byte) []byte {
	if r.empty() {
		return b
	}
	for _, key := range r.ordered {
		placeholder := []byte(r.placeholders[key])
		b = bytes.ReplaceAll(b, []byte(key), placeholder)
		if escaped := jsonEscapedText(key); escaped != key {
			b = bytes.ReplaceAll(b, []byte(escaped), placeholder)
		}
	}
	return b
}

// restore turns every known placeholder in b back into its key, also inside a longer string as
// redact writes it, and reports the keys restored. A placeholder ends in 20 hex digits of an
// HMAC, so it never occurs by chance; the copy count still catches a key glued to other text.
func (r *configSecretRedactor) restore(b []byte, restored map[string]bool) []byte {
	if r.empty() {
		return b
	}
	for placeholder, key := range r.keys {
		if bytes.Contains(b, []byte(placeholder)) {
			b = bytes.ReplaceAll(b, []byte(placeholder), []byte(key))
			restored[key] = true
		}
	}
	return b
}

// present lists the keys that occur in b, as text a caller who knows them would send.
func (r *configSecretRedactor) present(b []byte, found map[string]bool) {
	if r.empty() {
		return
	}
	text := string(b)
	for _, key := range r.ordered {
		if countTokenBounded(text, key) > 0 {
			found[key] = true
		}
	}
}

// jsonEscapedText returns s as it appears inside a JSON string written with HTML escaping.
func jsonEscapedText(s string) string {
	if !strings.ContainsAny(s, "<>&\"\\") {
		return s
	}
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "<", `\u003c`, ">", `\u003e`, "&", `\u0026`)
	return replacer.Replace(s)
}

func isSecretTokenByte(b byte) bool {
	return b == '-' || b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// tokenBoundedAt reports an occurrence of a length-n match at i that is not part of a longer token.
func tokenBoundedAt(b []byte, i, n int) bool {
	if i > 0 && isSecretTokenByte(b[i-1]) {
		return false
	}
	end := i + n
	return end >= len(b) || !isSecretTokenByte(b[end])
}

func countTokenBounded(s, sub string) int {
	if sub == "" {
		return 0
	}
	b := []byte(s)
	count := 0
	for start := 0; start <= len(b)-len(sub); {
		i := strings.Index(s[start:], sub)
		if i < 0 {
			break
		}
		i += start
		if tokenBoundedAt(b, i, len(sub)) {
			count++
			start = i + len(sub)
			continue
		}
		start = i + 1
	}
	return count
}

// containsUnknownPlaceholder reports text that still looks like a placeholder after restore:
// one from an older key or another hub, which must not be saved as if it were a key.
func containsUnknownPlaceholder(b []byte) bool {
	for start := 0; ; {
		i := bytes.Index(b[start:], []byte(redactedMarker))
		if i < 0 {
			return false
		}
		i += start
		digits := b[i+len(redactedMarker):]
		if len(digits) >= redactedHexLen {
			hexOnly := true
			for _, d := range digits[:redactedHexLen] {
				if !((d >= '0' && d <= '9') || (d >= 'a' && d <= 'f')) {
					hexOnly = false
					break
				}
			}
			if hexOnly {
				return true
			}
		}
		start = i + 1
	}
}

// configSecretWriteState is what a remote config write carries to the save paths.
type configSecretWriteState struct {
	baseline *config.Config
	// supplied lists the stored keys the caller sent as themselves, not as placeholders.
	supplied map[string]bool
	// stale is set when the body held a placeholder that matches no stored key.
	stale bool
}

// configSecretRedactorLocked builds the redactor for the current config. Callers hold h.mu.
// Placeholders use a key generated by this process, never one derived from the management
// key: a caller holding that key could otherwise test guesses at a short key offline.
func (h *Handler) configSecretRedactorLocked() *configSecretRedactor {
	if h.cfg == nil {
		return newConfigSecretRedactor(nil, placeholderKey)
	}
	return newConfigSecretRedactor(collectConfigSecretFields(h.cfg), placeholderKey)
}

// protectConfigSecrets hides stored keys from a remote caller's response and, on a config
// write, restores the placeholders it sends. It returns false when it has answered the
// request itself. The returned finish func must run after the handlers; flush=false (a
// panicking handler) drops the held response so recovery can answer instead.
func (h *Handler) protectConfigSecrets(c *gin.Context) (func(flush bool), bool) {
	if isLoopbackClient(c) {
		return func(bool) {}, true
	}
	// ?raw=true returns the stored file untouched. The redaction knows only the keys of the loaded
	// config in their plain spelling, so a key in a comment, in a file that no longer loads or in
	// an escaped YAML string would leave the hub. The parsed read stays available.
	if c.Request.Method == http.MethodGet && configV8RawYAMLRequested(c) && strings.HasSuffix(c.FullPath(), "/config.yaml") {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "the raw config file is only available on the hub's own host; read it without ?raw"})
		return func(bool) {}, false
	}
	// A byte range could split a key across two responses, past the redaction.
	c.Request.Header.Del("Range")
	h.mu.Lock()
	redactor := h.configSecretRedactorLocked()
	var baseline *config.Config
	mutating := c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead && c.Request.Method != http.MethodOptions
	if mutating && h.cfg != nil {
		baseline = h.cfg.CloneForRuntime()
	}
	h.mu.Unlock()

	if mutating {
		state := &configSecretWriteState{baseline: baseline, supplied: map[string]bool{}}
		restoreHere := configSecretRestoreRoutes[c.FullPath()]
		restored := map[string]bool{}
		if rawQuery := c.Request.URL.RawQuery; rawQuery != "" {
			query := c.Request.URL.Query()
			for name, values := range query {
				for i, value := range values {
					redactor.present([]byte(value), state.supplied)
					if restoreHere {
						values[i] = string(redactor.restore([]byte(value), restored))
						if containsUnknownPlaceholder([]byte(values[i])) {
							abortStalePlaceholder(c)
							return func(bool) {}, false
						}
					}
				}
				query[name] = values
			}
			if restoreHere {
				c.Request.URL.RawQuery = query.Encode()
			}
		}
		if c.Request.Body != nil && c.Request.Body != http.NoBody && !strings.HasPrefix(strings.ToLower(c.ContentType()), "multipart/") {
			// The body is read when the handler reads it, so a read error (such as the body
			// limit) reaches the handler as before and its own snapshot still comes first.
			c.Request.Body = &configSecretBody{src: c.Request.Body, process: func(body []byte) ([]byte, error) {
				redactor.present(body, state.supplied)
				if !restoreHere {
					return body, nil
				}
				body = redactor.restore(body, restored)
				if containsUnknownPlaceholder(body) {
					state.stale = true
					return nil, errStaleRedactedKey
				}
				return body, nil
			}}
			if restoreHere && c.Request.ContentLength != 0 {
				c.Request.ContentLength = -1
				c.Request.Header.Del("Content-Length")
			}
		}
		c.Set(configSecretWriteStateKey, state)
	}

	if redactor.empty() && !mutating {
		return func(bool) {}, true
	}
	original := c.Writer
	writer := &secretRedactingWriter{ResponseWriter: original}
	c.Writer = writer
	return func(flush bool) {
		c.Writer = original
		if !flush {
			return
		}
		if value, ok := c.Get(configSecretWriteStateKey); ok {
			if state, _ := value.(*configSecretWriteState); state != nil && state.stale {
				original.Header().Del("ETag")
				original.Header().Del("Content-Length")
				original.Header().Set("Content-Type", "application/json; charset=utf-8")
				original.WriteHeader(http.StatusConflict)
				_, _ = original.Write([]byte(staleRedactedKeyBody))
				return
			}
		}
		writer.flushTo(original, redactor)
	}, true
}

var errStaleRedactedKey = errors.New("a hidden key placeholder does not match any key stored on this hub")

const staleRedactedKeyBody = `{"error":"stale_redacted_key","message":"a hidden key placeholder does not match any key stored on this hub; read the config again and resend"}`

// configSecretBody restores placeholders in a request body the first time it is read.
type configSecretBody struct {
	src     io.ReadCloser
	process func([]byte) ([]byte, error)
	reader  io.Reader
}

func (b *configSecretBody) Read(p []byte) (int, error) {
	if b.reader == nil {
		data, errRead := io.ReadAll(b.src)
		switch {
		case errRead != nil:
			b.reader = io.MultiReader(bytes.NewReader(data), errorReader{errRead})
		default:
			out, errProcess := b.process(data)
			if errProcess != nil {
				b.reader = errorReader{errProcess}
			} else {
				b.reader = bytes.NewReader(out)
			}
		}
	}
	return b.reader.Read(p)
}

func (b *configSecretBody) Close() error { return b.src.Close() }

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }

func abortStalePlaceholder(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusConflict, gin.H{
		"error":   "stale_redacted_key",
		"message": "a hidden key placeholder does not match any key stored on this hub; read the config again and resend",
	})
}

// secretRedactingWriter holds a management response until the handler finishes, so its
// keys can be replaced before any byte reaches a remote caller. Management responses are
// small and none streams.
type secretRedactingWriter struct {
	gin.ResponseWriter
	buf    bytes.Buffer
	status int
}

func (w *secretRedactingWriter) WriteHeader(code int) {
	if code > 0 && w.buf.Len() == 0 {
		w.status = code
	}
}

func (w *secretRedactingWriter) WriteHeaderNow() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
}

func (w *secretRedactingWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.buf.Write(b)
}

func (w *secretRedactingWriter) WriteString(s string) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.buf.WriteString(s)
}

func (w *secretRedactingWriter) Status() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *secretRedactingWriter) Size() int {
	if w.status == 0 && w.buf.Len() == 0 {
		return -1
	}
	return w.buf.Len()
}

func (w *secretRedactingWriter) Written() bool { return w.status != 0 }

// Flush is a no-op: the response is held until the handler returns.
func (w *secretRedactingWriter) Flush() {}

func (w *secretRedactingWriter) flushTo(dst gin.ResponseWriter, redactor *configSecretRedactor) {
	if w.status == 0 && w.buf.Len() == 0 {
		return
	}
	body := redactor.redact(w.buf.Bytes())
	if dst.Header().Get("Content-Length") != "" {
		dst.Header().Set("Content-Length", strconv.Itoa(len(body)))
	}
	if w.status != 0 {
		dst.WriteHeader(w.status)
	}
	if len(body) > 0 {
		if _, errWrite := dst.Write(body); errWrite != nil {
			log.WithError(errWrite).Debug("management: writing redacted response")
		}
	}
}

// refuseHiddenKeyRedirectLocked refuses a remote config write that would send a stored key
// somewhere it did not go before, or copy it into a field that does not hold keys, when the
// caller did not send that key itself. nextDoc and baseDoc are the YAML documents to compare;
// nil encodes the config structs instead. It answers 403 and returns true when it refuses.
// Callers hold h.mu.
func (h *Handler) refuseHiddenKeyRedirectLocked(c *gin.Context, next *config.Config, nextDoc, baseDoc *yaml.Node) bool {
	return h.refuseHiddenKeyRedirectFromLocked(c, nil, next, nextDoc, baseDoc)
}

// refuseRawConfigWriteLocked applies refuseHiddenKeyRedirectLocked to a write of whole config
// bytes, comparing against the file on disk parsed the same way as the new bytes.
func (h *Handler) refuseRawConfigWriteLocked(c *gin.Context, data, onDisk []byte) bool {
	if c == nil || isLoopbackClient(c) {
		return false
	}
	next, errNext := config.ParseConfigBytes(data)
	base, errBase := config.ParseConfigBytes(onDisk)
	if errNext != nil || errBase != nil {
		// The handler validates the new bytes itself; without a readable baseline the
		// in-memory config stands in.
		base = nil
		if errNext != nil {
			return false
		}
	}
	return h.refuseHiddenKeyRedirectFromLocked(c, base, next, parseConfigNode(data), parseConfigNode(onDisk))
}

func (h *Handler) refuseHiddenKeyRedirectFromLocked(c *gin.Context, base, next *config.Config, nextDoc, baseDoc *yaml.Node) bool {
	if c == nil || isLoopbackClient(c) {
		return false
	}
	value, ok := c.Get(configSecretWriteStateKey)
	state, _ := value.(*configSecretWriteState)
	if !ok || state == nil || state.baseline == nil || next == nil {
		return false
	}
	if base == nil {
		base = state.baseline
		baseDoc = nil
	}
	// Plugins run as native code inside the hub and can read every key, and store-auth sends
	// any environment variable to a matching registry, so where plugins come from is set only
	// on the hub's own host.
	if !pluginLoadingSettingsEqual(base.Plugins, next.Plugins) {
		h.answerHostOnly(c, "plugin loading settings (plugins.enabled, dir, store-sources, store-auth)")
		return true
	}
	baseFields := collectConfigSecretFields(base)
	if len(baseFields) == 0 {
		return false
	}
	baseDests := map[string]map[string]bool{}
	baseCounts := map[string]int{}
	for _, field := range baseFields {
		if baseDests[field.value] == nil {
			baseDests[field.value] = map[string]bool{}
		}
		baseDests[field.value][field.dest] = true
		baseCounts[field.value]++
	}
	nextCounts := map[string]int{}
	for _, field := range collectConfigSecretFields(next) {
		nextCounts[field.value]++
		dests, stored := baseDests[field.value]
		if stored && !dests[field.dest] && !state.supplied[field.value] {
			h.answerHiddenKeyRedirect(c, "a hidden key cannot be pointed at a new address or section")
			return true
		}
	}
	// A key copied into any other field (a header, a payload rule, a plugin's settings) could
	// be sent anywhere, so a hidden key may appear outside key fields no more often than before.
	if nextDoc == nil {
		nextDoc = encodeConfigNode(next)
	}
	if baseDoc == nil {
		baseDoc = encodeConfigNode(base)
	}
	for key := range baseDests {
		if state.supplied[key] {
			continue
		}
		nextExtra := countSecretInNode(nextDoc, key, 0) - nextCounts[key]
		baseExtra := countSecretInNode(baseDoc, key, 0) - baseCounts[key]
		if nextExtra > baseExtra && nextExtra > 0 {
			h.answerHiddenKeyRedirect(c, "a hidden key can only be kept in the field that holds it")
			return true
		}
	}
	return false
}

func pluginLoadingSettingsEqual(a, b config.PluginsConfig) bool {
	return reflect.DeepEqual(normalizedPluginLoadingSettings(a), normalizedPluginLoadingSettings(b))
}

// normalizedPluginLoadingSettings applies the normalization a parsed config receives to
// one side of the host-only comparison. The configs compared here may never have been
// parsed from YAML: an in-memory runtime snapshot can replace h.cfg through SetConfig
// between a request's baseline snapshot and its save, and such a snapshot can carry zero
// values where a loaded config carries defaults. Comparing raw fields then reads the
// reload as a plugin loading change made by the remote write, so both sides are normalized
// first: an unset dir is the default dir, and absent or empty store sources and auth are
// none. Values that differ after normalization still differ before it.
func normalizedPluginLoadingSettings(p config.PluginsConfig) config.PluginsConfig {
	dir, errDir := config.ResolvePluginsDir(p.Dir)
	if errDir != nil {
		// Only a tilde that cannot expand fails; keep the raw value so a broken dir
		// still compares unequal to a working one.
		dir = strings.TrimSpace(p.Dir)
	}
	out := config.PluginsConfig{
		Enabled:   p.Enabled,
		Dir:       dir,
		StoreAuth: sdkpluginstore.NormalizeAuthConfigs(p.StoreAuth),
	}
	for _, source := range p.StoreSources {
		if source = strings.TrimSpace(source); source != "" {
			out.StoreSources = append(out.StoreSources, source)
		}
	}
	return out
}

func (h *Handler) answerHostOnly(c *gin.Context, what string) {
	log.WithField("path", c.FullPath()).Warn("management: refused a remote change to a host-only setting")
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
		"error":   "host_only_setting",
		"message": what + " can be changed only on the hub's own host",
	})
}

func (h *Handler) answerHiddenKeyRedirect(c *gin.Context, reason string) {
	log.WithField("path", c.FullPath()).Warn("management: refused a config write that would send a hidden key elsewhere")
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
		"error":   "hidden_key_destination",
		"message": reason + "; send the key itself to use it there, or edit config.yaml on the hub's own host",
	})
}

// restoreConfigAfterRefusalLocked reloads the config a list handler changed in memory before
// its save was refused. Callers hold h.mu.
func (h *Handler) restoreConfigAfterRefusalLocked(c *gin.Context) {
	var home config.HomeConfig
	if h.cfg != nil {
		home = h.cfg.Home
	}
	if h.configFilePath != "" {
		if loaded, err := config.LoadConfig(h.configFilePath); err == nil && loaded != nil {
			loaded.Home = home
			h.cfg = loaded
			return
		}
	}
	if value, ok := c.Get(configSecretWriteStateKey); ok {
		if state, _ := value.(*configSecretWriteState); state != nil && state.baseline != nil {
			h.cfg = state.baseline
		}
	}
}

func encodeConfigNode(cfg *config.Config) *yaml.Node {
	if cfg == nil {
		return nil
	}
	var node yaml.Node
	if err := node.Encode(cfg); err != nil {
		log.WithError(err).Warn("management: cannot encode config to compare hidden keys")
		return nil
	}
	return &node
}

func parseConfigNode(data []byte) *yaml.Node {
	var node yaml.Node
	if err := yaml.Unmarshal(data, &node); err != nil {
		return nil
	}
	return &node
}

// countSecretInNode counts the copies of key in the document's parsed scalars (keys and values),
// following aliases, so neither an anchor nor YAML escaping can copy a key without it being
// counted. Any substring counts: a key glued to other text is still sent.
func countSecretInNode(node *yaml.Node, key string, depth int) int {
	if node == nil || depth > 64 {
		return 0
	}
	switch node.Kind {
	case yaml.ScalarNode:
		return strings.Count(node.Value, key)
	case yaml.AliasNode:
		return countSecretInNode(node.Alias, key, depth+1)
	}
	total := 0
	for _, child := range node.Content {
		total += countSecretInNode(child, key, depth+1)
	}
	return total
}

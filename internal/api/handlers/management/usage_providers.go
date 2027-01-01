package management

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	gjson "github.com/MoeForge/moego/ojson"
	devinauth "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/devin"
	kimiauth "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/kimi"
	xaiauth "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/xai"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/buildinfo"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const (
	usageWeekMinutes  = 7 * 24 * 60
	usageMonthMinutes = 30 * 24 * 60
)

// fireworksAPIBase serves the Nexus plan usage the Fireworks Nexus desktop app reads;
// stencilUsageURL serves the Stencil Cloud (omp pass) windows. Tests point them at a local server.
var (
	fireworksAPIBase = "https://api.fireworks.ai"
	stencilUsageURL  = "https://cloud.stencil.so/v1/usage"
)

// metaUsageURL is Muse's key-mint call, which also reports the subscription windows.
// A test points it at a local server.
var metaUsageURL = "https://api.meta.ai/muse-code/key"

// usageResult is one provider usage reading. Claude and Codex return their main
// windows as the quota headers their responses carry, so consume-first ranks on
// them; windows holds everything else.
type usageResult struct {
	plan    string
	windows []coreauth.UsageWindow
	headers http.Header
	partial bool
	// declaredWindows names the main windows the response explicitly declared:
	// a complete window object, an explicit null window (Codex's
	// secondary_window on Pro logins is null, as is Claude's five_hour on
	// accounts with no session limit), or a Claude window at 0% with no
	// reset. A window the response omitted or left malformed is absent, so
	// completeness follows what the provider declared, never a plan name
	// (t47579).
	declaredWindows map[string]bool
	// openWindows are declared windows that are open with no reset time yet:
	// Claude windows (main or model-scoped) reporting 0% with resets_at null
	// or absent, as a recorded idle response does for five_hour. They carry
	// no reset for display; the early-reset release path gives them a reset
	// one window length ahead, the same accounting consume-first uses.
	openWindows []coreauth.UsageWindow
	// signals are quota signals in the credential's own format (Devin), observed like headers.
	signals map[string]string
	balance *usageBalance
	// banked is read only when bankedRead is set, so a failed read keeps the
	// last known list.
	banked     []usageCredit
	bankedRead bool
}

// usageBalance is money left on an API account: a prepaid balance, or the
// monthly credit grant with its size in Total.
type usageBalance struct {
	Left     float64 `json:"left"`
	Total    float64 `json:"total,omitempty"`
	Currency string  `json:"currency"`
}

// usageCredit is one banked Codex rate-limit reset. Each clears a spent
// window once and lapses at ExpiresAt; it is redeemed in Codex itself.
type usageCredit struct {
	// ID, UsableNow and UnavailableReason are a Claude grant's own, so a reader
	// can list and redeem it without asking Anthropic again (t40457); Codex
	// credits carry none of them.
	ID string `json:"id,omitempty"`
	// Label names a Claude grant; Codex credits carry none.
	Label             string    `json:"label,omitempty"`
	ExpiresAt         time.Time `json:"expires_at,omitzero"`
	UsableNow         *bool     `json:"usable_now,omitempty"`
	UnavailableReason string    `json:"unavailable_reason,omitempty"`
}

// usageClaudeFallbackUserAgent is the Claude Code version the usage endpoint
// is asked with when the hub has no measured baseline. An old version answers
// ineligible_reason cli_version, so raise it with the baseline.
const usageClaudeFallbackUserAgent = "claude-cli/2.1.321 (external, cli)"

type usageUserAgentKey struct{}

// usageClaudeUserAgent reads the Claude Code user agent pollUsage put on ctx.
func usageClaudeUserAgent(ctx context.Context) string {
	if ua, _ := ctx.Value(usageUserAgentKey{}).(string); strings.TrimSpace(ua) != "" {
		return strings.TrimSpace(ua)
	}
	return usageClaudeFallbackUserAgent
}

type usageFetcher func(ctx context.Context, client *http.Client, auth *coreauth.Auth, token string) (usageResult, error)

// usageKind names the fetcher for a credential: its provider for a login, or
// for an API key from the config file the service its base URL points at.
// Empty when the credential has no usage endpoint.
func usageKind(auth *coreauth.Auth) string {
	if auth.AuthSourceKind() != coreauth.AuthSourceConfig {
		return strings.ToLower(strings.TrimSpace(auth.Provider))
	}
	base, errParse := url.Parse(strings.TrimSpace(auth.Attributes["base_url"]))
	if errParse != nil {
		return ""
	}
	switch host := strings.ToLower(base.Hostname()); {
	case host == "opencode.ai" && strings.Contains(base.Path, "/go"):
		return "opencode-go"
	case host == "api.fireworks.ai":
		return "fireworks"
	case host == "cloud.stencil.so":
		return "stencil"
	}
	return ""
}

// usageFetchers maps a usage kind to the endpoint CodexBar reads for it.
var usageFetchers = map[string]usageFetcher{
	"claude": func(ctx context.Context, client *http.Client, _ *coreauth.Auth, token string) (usageResult, error) {
		body, err := usageRequest(ctx, client, http.MethodGet, "https://api.anthropic.com/api/oauth/usage?cedar_ember=1&skip_spend=1", nil, map[string]string{
			"Authorization":  "Bearer " + token,
			"anthropic-beta": "oauth-2025-04-20",
			"User-Agent":     usageClaudeUserAgent(ctx),
		})
		result := parseClaudeUsage(body)
		if err == nil && body.Get("cedar_ember").IsObject() {
			result.banked, result.bankedRead = parseClaudeGrants(body, time.Now()), true
		}
		return result, err
	},
	"codex": func(ctx context.Context, client *http.Client, auth *coreauth.Auth, token string) (usageResult, error) {
		headers := map[string]string{"Authorization": "Bearer " + token}
		if accountID := codexAccountID(auth); accountID != "" {
			headers["ChatGPT-Account-Id"] = accountID
		}
		body, err := usageRequest(ctx, client, http.MethodGet, "https://chatgpt.com/backend-api/wham/usage", nil, headers)
		result := parseCodexUsage(body)
		if err != nil {
			return result, err
		}
		headers["OpenAI-Beta"] = "codex-1"
		headers["originator"] = "Codex Desktop"
		credits, errCredits := usageRequest(ctx, client, http.MethodGet, "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits", nil, headers)
		if errCredits != nil {
			log.WithError(errCredits).Debug("usage refresh: codex banked resets")
			return result, nil
		}
		result.banked, result.bankedRead = parseCodexResetCredits(credits, time.Now()), true
		return result, nil
	},
	"kimi": func(ctx context.Context, client *http.Client, auth *coreauth.Auth, token string) (usageResult, error) {
		base := kimiauth.KimiAPIBaseURL
		if kimiauth.IsKimiAIAuth(auth) {
			base = kimiauth.KimiAIAPIBaseURL
		}
		body, err := usageRequest(ctx, client, http.MethodGet, base+"/v1/usages", nil, map[string]string{"Authorization": "Bearer " + token})
		return parseKimiUsage(body), err
	},
	"xai": func(ctx context.Context, client *http.Client, _ *coreauth.Auth, token string) (usageResult, error) {
		body, err := usageRequest(ctx, client, http.MethodGet, xaiauth.CLIChatProxyBaseURL+"/billing?format=credits", nil, map[string]string{
			"Authorization":    "Bearer " + token,
			"x-xai-token-auth": "xai-grok-cli",
		})
		return parseXAIUsage(body), err
	},
	// Antigravity is read only through Google's own `agy usage --json` (usage_agy.go).
	// The token and HTTP client are unused on purpose; pollUsage never resolves a token for it.
	"antigravity": func(ctx context.Context, _ *http.Client, auth *coreauth.Auth, _ string) (usageResult, error) {
		result, _, err := agyUsage.readFor(ctx, auth)
		return result, err
	},
	// Muse reports usage on the call that mints its API key. The minted key is
	// discarded; the executor keeps the one it already holds. Current clients
	// (Muse CLI, CodexBar, goose, 29 Nov 2026) send an empty body and name the
	// API version: repeating the token in the body, or the old 1.0.2 user agent,
	// comes back with the plan and no subs_usage.
	"meta": func(ctx context.Context, client *http.Client, _ *coreauth.Auth, token string) (usageResult, error) {
		body, err := usageRequest(ctx, client, http.MethodPost, metaUsageURL, []byte("{}"), map[string]string{
			"Authorization": "Bearer " + token,
			"Content-Type":  "application/json",
			"User-Agent":    "muse-code/1.4.14",
			"x-api-version": "1.0.0",
		})
		return parseMetaUsage(body), err
	},
	// Devin reports its daily and weekly quota on the seat-management status
	// call its executor makes, with the CLI login's own session token.
	"devin": func(ctx context.Context, client *http.Client, auth *coreauth.Auth, token string) (usageResult, error) {
		seed, _ := auth.Metadata["device_seed"].(string)
		status, err := devinauth.NewDevinAuthService(client).FetchUserStatus(ctx, token, seed)
		if err != nil {
			return usageResult{}, err
		}
		return devinUsage(status), nil
	},
	"fireworks": fetchFireworksNexusUsage,
	// Stencil Cloud's omp pass is shown, never routed: its config group has no models.
	// Cloudflare there refuses Python-urllib's user agent (error 1010); the hub's own
	// CLIProxyAPI/<version> is accepted (checked 21 Dec 2026).
	"stencil": func(ctx context.Context, client *http.Client, _ *coreauth.Auth, token string) (usageResult, error) {
		body, err := usageRequest(ctx, client, http.MethodGet, stencilUsageURL, nil, map[string]string{"Authorization": "Bearer " + token})
		return parseStencilUsage(body), err
	},
	"opencode-go": func(ctx context.Context, client *http.Client, _ *coreauth.Auth, token string) (usageResult, error) {
		body, err := usageRequest(ctx, client, http.MethodGet, "https://opencode.ai/zen/go/v1/usage", nil, map[string]string{"Authorization": "Bearer " + token})
		return parseOpenCodeGoUsage(body, time.Now()), err
	},
}

// usageHTTPError is a non-2xx reply from a usage endpoint.
type usageHTTPError struct {
	status     int
	retryAfter string
}

func (e usageHTTPError) Error() string {
	return fmt.Sprintf("usage endpoint returned HTTP %d", e.status)
}

// usageUnauthorized reports whether a usage endpoint refused the token with 401.
func usageUnauthorized(err error) bool {
	var httpErr usageHTTPError
	return errors.As(err, &httpErr) && httpErr.status == http.StatusUnauthorized
}

// usageRequest sends one usage request and returns the JSON body of a 2xx reply.
func usageRequest(ctx context.Context, client *http.Client, method, url string, payload []byte, headers map[string]string) (gjson.Result, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, errRequest := http.NewRequestWithContext(ctx, method, url, body)
	if errRequest != nil {
		return gjson.Result{}, errRequest
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "CLIProxyAPI/"+buildinfo.Version)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, errDo := client.Do(req)
	if errDo != nil {
		return gjson.Result{}, fmt.Errorf("usage request failed: %w", errDo)
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Errorf("usage refresh: close response body: %v", errClose)
		}
	}()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return gjson.Result{}, usageHTTPError{status: resp.StatusCode, retryAfter: resp.Header.Get("Retry-After")}
	}
	data, errRead := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if errRead != nil {
		return gjson.Result{}, fmt.Errorf("read usage response: %w", errRead)
	}
	if !gjson.ValidBytes(data) {
		return gjson.Result{}, errors.New("usage endpoint returned invalid JSON")
	}
	return gjson.ParseBytes(data), nil
}

func usageTime(values ...gjson.Result) time.Time {
	for _, value := range values {
		if value.Type == gjson.Number {
			if seconds := value.Int(); seconds > 1e11 {
				// Milliseconds (GLM).
				return time.UnixMilli(seconds).UTC()
			} else if seconds > 0 {
				return time.Unix(seconds, 0).UTC()
			}
			continue
		}
		if parsed, errParse := time.Parse(time.RFC3339, strings.TrimSpace(value.String())); errParse == nil {
			return parsed.UTC()
		}
	}
	return time.Time{}
}

func formatUsageFloat(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// claudeWindowMinutes is the length of a named Claude main window.
func claudeWindowMinutes(name string) float64 {
	if name == "7d" {
		return usageWeekMinutes
	}
	return 300
}

// parseClaudeUsage maps /api/oauth/usage onto the rate-limit headers Claude
// sends on responses (utilization as a 0-1 fraction, reset as Unix seconds).
// Model-scoped weekly limits become extra windows.
func parseClaudeUsage(body gjson.Result) usageResult {
	result := usageResult{headers: http.Header{}, declaredWindows: map[string]bool{}}
	for _, window := range []struct{ key, name string }{{"five_hour", "5h"}, {"seven_day", "7d"}} {
		value := body.Get(window.key)
		// An explicit null bucket is a declared window with no limit (a
		// verified Max account reports five_hour: null beside a running
		// weekly window), so the read still declares it. A missing key
		// declares nothing.
		if value.Exists() && value.Type == gjson.Null {
			result.declaredWindows[window.name] = true
			continue
		}
		utilization := value.Get("utilization")
		if !value.IsObject() || !utilization.Exists() {
			continue
		}
		result.declaredWindows[window.name] = true
		reset := usageTime(value.Get("resets_at"))
		if reset.IsZero() {
			// 0% with no reset is an unstarted window (a recorded idle reply:
			// five_hour {utilization 0, resets_at null}); open, never partial.
			// Any other figure without a reset is still partial below.
			if utilization.Float() == 0 {
				result.openWindows = append(result.openWindows, coreauth.UsageWindow{WindowMinutes: claudeWindowMinutes(window.name)})
				continue
			}
			result.partial = true
			continue
		}
		prefix := "anthropic-ratelimit-unified-" + window.name + "-"
		result.headers.Set(prefix+"utilization", formatUsageFloat(utilization.Float()/100))
		result.headers.Set(prefix+"reset", strconv.FormatInt(reset.Unix(), 10))
	}
	for _, window := range []struct{ key, label string }{{"seven_day_opus", "Opus"}, {"seven_day_sonnet", "Sonnet"}} {
		if value := body.Get(window.key); value.IsObject() {
			if !value.Get("utilization").Exists() {
				result.partial = true
				continue
			}
			reset := usageTime(value.Get("resets_at"))
			if reset.IsZero() {
				if value.Get("utilization").Float() == 0 {
					result.openWindows = append(result.openWindows, coreauth.UsageWindow{Label: window.label, WindowMinutes: usageWeekMinutes})
					continue
				}
				result.partial = true
				continue
			}
			result.windows = append(result.windows, coreauth.UsageWindow{Label: window.label, UsedPercent: value.Get("utilization").Float(),
				WindowMinutes: usageWeekMinutes, ResetAt: reset})
		}
	}
	for _, limit := range body.Get("limits").Array() {
		name := strings.TrimSpace(limit.Get("scope.model.display_name").String())
		if limit.Get("kind").String() != "weekly_scoped" || name == "" || strings.EqualFold(name, "all models") {
			continue
		}
		if !limit.Get("percent").Exists() {
			result.partial = true
			continue
		}
		reset := usageTime(limit.Get("resets_at"))
		if reset.IsZero() {
			if limit.Get("percent").Float() == 0 {
				result.openWindows = append(result.openWindows, coreauth.UsageWindow{Label: name + " only", WindowMinutes: usageWeekMinutes})
				continue
			}
			result.partial = true
			continue
		}
		result.windows = append(result.windows, coreauth.UsageWindow{Label: name + " only", UsedPercent: limit.Get("percent").Float(),
			WindowMinutes: usageWeekMinutes, ResetAt: reset})
	}
	return result
}

// parseCodexUsage maps /backend-api/wham/usage onto the x-codex-* headers Codex
// sends on responses. Per-model additional limits become extra windows.
func parseCodexUsage(body gjson.Result) usageResult {
	result := usageResult{plan: body.Get("plan_type").String(), headers: http.Header{}, declaredWindows: map[string]bool{}}
	rateLimit := body.Get("rate_limit")
	for _, window := range []struct{ key, name, prefix string }{{"primary_window", "primary", "x-codex-primary-"}, {"secondary_window", "secondary", "x-codex-secondary-"}} {
		value := body.Get("rate_limit." + window.key)
		// An explicit null window is declared and carries no limit: Pro
		// logins answer secondary_window: null beside a weekly primary
		// (t47579). A missing key, or a window object without its used
		// figure, declares nothing complete.
		if value.Exists() && value.Type == gjson.Null {
			if rateLimit.IsObject() {
				result.declaredWindows[window.name] = true
			}
			continue
		}
		usedPercent := value.Get("used_percent")
		if !value.IsObject() || !usedPercent.Exists() {
			continue
		}
		result.declaredWindows[window.name] = true
		if usageTime(value.Get("reset_at")).IsZero() && !value.Get("reset_after_seconds").Exists() {
			result.partial = true
		}
		result.headers.Set(window.prefix+"used-percent", formatUsageFloat(usedPercent.Float()))
		if seconds := value.Get("limit_window_seconds").Float(); seconds > 0 {
			result.headers.Set(window.prefix+"window-minutes", formatUsageFloat(seconds/60))
		}
		if reset := usageTime(value.Get("reset_at")); !reset.IsZero() {
			result.headers.Set(window.prefix+"reset-at", strconv.FormatInt(reset.Unix(), 10))
		} else if after := value.Get("reset_after_seconds"); after.Exists() {
			result.headers.Set(window.prefix+"reset-after-seconds", formatUsageFloat(after.Float()))
		}
	}
	if !rateLimit.IsObject() {
		result.partial = true
	}
	// The credit balance a Pro or Team account can spend past its included
	// window (a granted pool such as the ChatGPT Pro credits, t10647). The
	// listing shows it as usage.balance, which allowances prints.
	if credits := body.Get("credits"); credits.IsObject() &&
		credits.Get("has_credits").Bool() && !credits.Get("unlimited").Bool() &&
		credits.Get("balance").Exists() {
		result.balance = &usageBalance{Left: credits.Get("balance").Float(), Currency: "credits"}
	}
	for _, extra := range body.Get("additional_rate_limits").Array() {
		for _, key := range []string{"primary_window", "secondary_window"} {
			if value := extra.Get("rate_limit." + key); value.IsObject() {
				if !value.Get("used_percent").Exists() || usageTime(value.Get("reset_at")).IsZero() {
					result.partial = true
					continue
				}
				result.windows = append(result.windows, coreauth.UsageWindow{Label: extra.Get("limit_name").String(), UsedPercent: value.Get("used_percent").Float(),
					WindowMinutes: value.Get("limit_window_seconds").Float() / 60, ResetAt: usageTime(value.Get("reset_at"))})
			}
		}
	}
	return result
}

func codexAccountID(auth *coreauth.Auth) string {
	if accountID, _ := auth.Metadata["account_id"].(string); strings.TrimSpace(accountID) != "" {
		return strings.TrimSpace(accountID)
	}
	accountID, _ := extractCodexIDTokenClaims(auth)["chatgpt_account_id"].(string)
	return accountID
}

var kimiPlanNames = map[string]string{
	"LEVEL_FREE": "Adagio", "LEVEL_TRIAL": "Andante", "LEVEL_BASIC": "Moderato",
	"LEVEL_INTERMEDIATE": "Allegretto", "LEVEL_ADVANCED": "Allegro",
}

// parseKimiUsage reads /coding/v1/usages: ratio pools under "usages" when
// present, else the older "usage" (weekly) and "limits" (short windows) counts.
func parseKimiUsage(body gjson.Result) usageResult {
	level := body.Get("user.membership.level").String()
	result := usageResult{plan: kimiPlanNames[level]}
	if result.plan == "" {
		result.plan = level
	}
	for _, pool := range []struct {
		key     string
		minutes float64
	}{{"limit_5h", 300}, {"limit_7d", usageWeekMinutes}, {"limit_month_total", usageMonthMinutes}} {
		value := body.Get("usages." + pool.key)
		if ratio := value.Get("used_ratio"); ratio.Exists() {
			result.windows = append(result.windows, coreauth.UsageWindow{UsedPercent: min(1, ratio.Float()) * 100,
				WindowMinutes: pool.minutes, ResetAt: usageTime(value.Get("reset_time"))})
		}
	}
	if len(result.windows) > 0 {
		return result
	}
	if window, ok := kimiDetailWindow(body.Get("usage"), usageWeekMinutes); ok {
		result.windows = append(result.windows, window)
	}
	units := map[string]float64{"TIME_UNIT_MINUTE": 1, "TIME_UNIT_HOUR": 60, "TIME_UNIT_DAY": 24 * 60}
	for _, limit := range body.Get("limits").Array() {
		minutes := limit.Get("window.duration").Float() * units[limit.Get("window.timeUnit").String()]
		if window, ok := kimiDetailWindow(limit.Get("detail"), minutes); ok {
			result.windows = append(result.windows, window)
		}
	}
	return result
}

func kimiDetailWindow(detail gjson.Result, minutes float64) (coreauth.UsageWindow, bool) {
	limit := detail.Get("limit").Float()
	if limit <= 0 {
		return coreauth.UsageWindow{}, false
	}
	used := detail.Get("used").Float()
	if !detail.Get("used").Exists() {
		used = limit - detail.Get("remaining").Float()
	}
	return coreauth.UsageWindow{UsedPercent: used / limit * 100, WindowMinutes: minutes,
		ResetAt: usageTime(detail.Get("resetTime"), detail.Get("resetAt"), detail.Get("reset_time"), detail.Get("reset_at"))}, true
}

// parseXAIUsage reads Grok's credit billing: one window, the billing period.
func parseXAIUsage(body gjson.Result) usageResult {
	billing := body.Get("config")
	result := usageResult{plan: billing.Get("subscriptionTier").String()}
	if result.plan == "" {
		result.plan = body.Get("subscriptionTier").String()
	}
	percent := billing.Get("creditUsagePercent")
	used := percent.Float()
	start := usageTime(billing.Get("currentPeriod.start"), billing.Get("billingPeriodStart"))
	end := usageTime(billing.Get("currentPeriod.end"), billing.Get("billingPeriodEnd"))
	if !percent.Exists() {
		if limit := billing.Get("onDemandCap.val").Float(); limit > 0 {
			used = billing.Get("onDemandUsed.val").Float() / limit * 100
		} else if end.IsZero() {
			return result
		}
		// With a billing period but no figure, the endpoint is leaving out a zero
		// (Grok Ultra at the start of its weekly pool, 1 Dec 2026, t30857): the
		// window is unused, so it is reported as 0% rather than not at all.
	}
	window := coreauth.UsageWindow{UsedPercent: used, ResetAt: end}
	if !start.IsZero() && end.After(start) {
		window.WindowMinutes = end.Sub(start).Minutes()
	}
	result.windows = append(result.windows, window)
	return result
}

// parseAntigravityUsage reads the Gemini quota group (the retired Claude/GPT pool is skipped)
// of buckets with a remaining fraction and a cadence. retrieveUserQuotaSummary wraps them
// in response or summary and uses camelCase; agy usage --json (1.5.31) puts the same
// groups under command.data in snake_case, and omits reset_time on an idle bucket.
func parseAntigravityUsage(body gjson.Result) usageResult {
	for _, wrapper := range []string{"response", "summary", "command.data"} {
		if body.Get(wrapper + ".groups").Exists() {
			body = body.Get(wrapper)
		}
	}
	var result usageResult
	for _, group := range body.Get("groups").Array() {
		label := group.Get("displayName").String()
		if label == "" {
			label = group.Get("name").String()
		}
		if antigravityThirdPartyGroup(label, group) {
			// The third-party pool (Claude and GPT through Antigravity) is retired (t40988):
			// nothing may spend it, so it is not reported.
			continue
		}
		for _, bucket := range group.Get("buckets").Array() {
			remaining := bucket.Get("remainingFraction")
			if !remaining.Exists() {
				remaining = bucket.Get("remaining_fraction")
			}
			if !remaining.Exists() {
				remaining = bucket.Get("remaining.remainingFraction")
			}
			if bucket.Get("disabled").Bool() || !remaining.Exists() {
				continue
			}
			result.windows = append(result.windows, coreauth.UsageWindow{Label: label,
				UsedPercent: 100 - remaining.Float()*100, WindowMinutes: antigravityBucketMinutes(bucket), ResetAt: usageTime(bucket.Get("resetTime"), bucket.Get("reset_time"))})
		}
	}
	return result
}

// antigravityThirdPartyGroup reports the Claude and GPT pool: agy names it "Claude and GPT
// models" (or "Third-Party Models" on a Workspace seat) and its buckets "3p-weekly" and "3p-5h".
func antigravityThirdPartyGroup(label string, group gjson.Result) bool {
	name := strings.ToLower(label)
	if strings.Contains(name, "third-party") || strings.Contains(name, "third party") ||
		strings.Contains(name, "claude") || strings.Contains(name, "gpt") {
		return true
	}
	for _, bucket := range group.Get("buckets").Array() {
		for _, key := range []string{"id", "bucketId"} {
			if strings.HasPrefix(strings.ToLower(bucket.Get(key).String()), "3p-") {
				return true
			}
		}
	}
	return false
}

func antigravityBucketMinutes(bucket gjson.Result) float64 {
	names := []string{bucket.Get("window").String()}
	if strings.TrimSpace(names[0]) == "" {
		names = []string{bucket.Get("bucketId").String(), bucket.Get("displayName").String()}
	}
	for _, name := range names {
		name = strings.ReplaceAll(strings.ToLower(name), "_", "-")
		switch {
		case strings.Contains(name, "5h"), strings.Contains(name, "5-hour"), strings.Contains(name, "five"), strings.Contains(name, "session"):
			return 300
		case strings.Contains(name, "week"):
			return usageWeekMinutes
		}
	}
	return 0
}

// parseMetaUsage reads subs_usage from Muse's key-mint response: a short window
// with its own length and a weekly window. It is null while both are idle.
func parseMetaUsage(body gjson.Result) usageResult {
	result := usageResult{plan: body.Get("subs_tier_name").String()}
	if window := body.Get("subs_usage.window"); window.IsObject() {
		result.windows = append(result.windows, coreauth.UsageWindow{UsedPercent: window.Get("used_percent").Float(),
			WindowMinutes: window.Get("window_duration_mins").Float(), ResetAt: usageTime(window.Get("resets_at"))})
	}
	if window := body.Get("subs_usage.weekly"); window.IsObject() {
		result.windows = append(result.windows, coreauth.UsageWindow{UsedPercent: window.Get("used_percent").Float(),
			WindowMinutes: usageWeekMinutes, ResetAt: usageTime(window.Get("resets_at"))})
	}
	return result
}

// parseCodexResetCredits lists the available banked resets, soonest expiry
// first and those without an expiry last.
func parseCodexResetCredits(body gjson.Result, now time.Time) []usageCredit {
	credits := make([]usageCredit, 0)
	for _, credit := range body.Get("credits").Array() {
		expires := usageTime(credit.Get("expires_at"))
		if credit.Get("status").String() == "available" && (expires.IsZero() || expires.After(now)) {
			credits = append(credits, usageCredit{ExpiresAt: expires})
		}
	}
	sort.SliceStable(credits, func(i, j int) bool {
		a, b := credits[i].ExpiresAt, credits[j].ExpiresAt
		return !a.IsZero() && (b.IsZero() || a.Before(b))
	})
	return credits
}

// usageTruncate keeps at most limit runes of text.
func usageTruncate(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// parseClaudeGrants lists one banked reset per remaining reset of each
// cedar_ember grant, soonest expiry first and those without an expiry last.
func parseClaudeGrants(body gjson.Result, now time.Time) []usageCredit {
	credits := make([]usageCredit, 0)
	for _, grant := range body.Get("cedar_ember.grants").Array() {
		expires := usageTime(grant.Get("ends_at"))
		if !expires.IsZero() && !expires.After(now) {
			continue
		}
		credit := usageCredit{
			ID:        strings.TrimSpace(grant.Get("id").String()),
			Label:     strings.TrimSpace(grant.Get("label").String()),
			ExpiresAt: expires,
		}
		if usable := grant.Get("usable_now"); usable.Exists() {
			value := usable.Bool()
			credit.UsableNow = &value
			if !value {
				credit.UnavailableReason = usageTruncate(strings.TrimSpace(grant.Get("unavailable_reason").String()), 300)
			}
		}
		for range min(grant.Get("resets_left").Int(), 100) {
			credits = append(credits, credit)
		}
	}
	sort.SliceStable(credits, func(i, j int) bool {
		a, b := credits[i].ExpiresAt, credits[j].ExpiresAt
		return !a.IsZero() && (b.IsZero() || a.Before(b))
	})
	return credits
}

// devinUsage turns Devin's remaining percentages into windows. A window with no
// reset time was not reported: its remaining 0 is protobuf's default, not spent.
func devinUsage(status *devinauth.DevinUserStatus) usageResult {
	result := usageResult{plan: status.Plan, signals: status.QuotaSignals()}
	for _, window := range []struct {
		left    int64
		minutes float64
		reset   time.Time
	}{
		{status.DailyQuotaRemainingPercent, 24 * 60, status.DailyQuotaResetAt},
		{status.WeeklyQuotaRemainingPercent, usageWeekMinutes, status.WeeklyQuotaResetAt},
	} {
		if !window.reset.IsZero() {
			result.windows = append(result.windows, coreauth.UsageWindow{UsedPercent: float64(100 - window.left), WindowMinutes: window.minutes, ResetAt: window.reset})
		}
	}
	return result
}

// parseOpenCodeGoUsage reads /zen/go/v1/usage: rolling 5-hour, weekly and
// monthly windows, each a used percent and seconds until it resets.
func parseOpenCodeGoUsage(body gjson.Result, now time.Time) usageResult {
	var result usageResult
	for _, window := range []struct {
		key     string
		minutes float64
	}{{"rolling", 300}, {"weekly", usageWeekMinutes}, {"monthly", usageMonthMinutes}} {
		value := body.Get("usage." + window.key)
		for _, key := range []string{"percent", "usagePercent", "usedPercent"} {
			if percent := value.Get(key); percent.Exists() {
				reset := usageTime(value.Get("resetAt"), value.Get("resetsAt"))
				if seconds := value.Get("resetInSec").Int(); seconds > 0 {
					reset = now.Add(time.Duration(seconds) * time.Second).UTC().Truncate(time.Second)
				}
				result.windows = append(result.windows, coreauth.UsageWindow{UsedPercent: percent.Float(), WindowMinutes: window.minutes, ResetAt: reset})
				break
			}
		}
	}
	return result
}

// fireworksNexusPaths caches each credential's nexusPlanUsage path, so a steady-state
// poll is one call. A 403 or 404 on the cached path drops it and the next poll looks again.
var fireworksNexusPaths sync.Map

// fetchFireworksNexusUsage reads the Fireworks Nexus plan with the API key itself:
// the account (from /v1/accounts), its user (from /users), then that user's
// nexusPlanUsage, the private call Fireworks' own Nexus desktop app makes.
func fetchFireworksNexusUsage(ctx context.Context, client *http.Client, auth *coreauth.Auth, token string) (usageResult, error) {
	headers := map[string]string{"Authorization": "Bearer " + token}
	cacheKey := usageTokenCacheKey(auth, token)
	if cached, ok := fireworksNexusPaths.Load(cacheKey); ok {
		body, err := usageRequest(ctx, client, http.MethodGet, fireworksAPIBase+cached.(string), nil, headers)
		var httpErr usageHTTPError
		if errors.As(err, &httpErr) && (httpErr.status == http.StatusNotFound || httpErr.status == http.StatusForbidden) {
			fireworksNexusPaths.Delete(cacheKey)
		}
		return parseFireworksNexusUsage(body), err
	}
	accounts, err := usageRequest(ctx, client, http.MethodGet, fireworksAPIBase+"/v1/accounts", nil, headers)
	if err != nil {
		return usageResult{}, fmt.Errorf("fireworks accounts: %w", err)
	}
	var lastErr error = errors.New("fireworks: no account with a Nexus plan user")
	for _, account := range accounts.Get("accounts").Array() {
		accountID := usageLastSegment(account.Get("name").String())
		if accountID == "" {
			continue
		}
		users, errUsers := usageRequest(ctx, client, http.MethodGet, fireworksAPIBase+"/v1/accounts/"+url.PathEscape(accountID)+"/users", nil, headers)
		if errUsers != nil {
			lastErr = fmt.Errorf("fireworks users: %w", errUsers)
			continue
		}
		for _, user := range users.Get("users").Array() {
			userID := usageLastSegment(user.Get("name").String())
			if userID == "" || user.Get("serviceAccount").Bool() {
				continue
			}
			path := "/v1/accounts/" + url.PathEscape(accountID) + "/users/" + url.PathEscape(userID) + "/nexusPlanUsage"
			body, errUsage := usageRequest(ctx, client, http.MethodGet, fireworksAPIBase+path, nil, headers)
			if errUsage != nil {
				lastErr = fmt.Errorf("fireworks nexus usage: %w", errUsage)
				continue
			}
			fireworksNexusPaths.Store(cacheKey, path)
			return parseFireworksNexusUsage(body), nil
		}
	}
	return usageResult{}, lastErr
}

// usageTokenCacheKey ties a cached lookup to the credential and its key, so a
// rotated key looks again.
func usageTokenCacheKey(auth *coreauth.Auth, token string) string {
	id := ""
	if auth != nil {
		id = auth.ID
	}
	sum := sha256.Sum256([]byte(token))
	return id + "|" + hex.EncodeToString(sum[:8])
}

func usageLastSegment(name string) string {
	name = strings.TrimRight(strings.TrimSpace(name), "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	return name
}

// parseFireworksNexusUsage reads nexusPlanUsage: the monthly plan window and the
// rolling 5-hour window, each a used percent with start and end times.
func parseFireworksNexusUsage(body gjson.Result) usageResult {
	var result usageResult
	if monthly := body.Get("monthly"); monthly.IsObject() && monthly.Get("usedPercent").Exists() {
		window := coreauth.UsageWindow{UsedPercent: monthly.Get("usedPercent").Float(), ResetAt: usageTime(monthly.Get("endTime"))}
		if start := usageTime(monthly.Get("startTime")); !start.IsZero() && window.ResetAt.After(start) {
			window.WindowMinutes = window.ResetAt.Sub(start).Minutes()
		}
		result.windows = append(result.windows, window)
	}
	if rolling := body.Get("rollingWindow"); rolling.IsObject() && rolling.Get("usedPercent").Exists() {
		result.windows = append(result.windows, coreauth.UsageWindow{UsedPercent: rolling.Get("usedPercent").Float(),
			WindowMinutes: 300, ResetAt: usageTime(rolling.Get("endTime"))})
	}
	return result
}

// parseStencilUsage reads Stencil Cloud's /v1/usage: the plan name and the
// rolling 5-hour and weekly windows as used fractions with Unix-second resets.
func parseStencilUsage(body gjson.Result) usageResult {
	result := usageResult{plan: strings.TrimSpace(body.Get("plan.name").String())}
	for _, window := range []struct {
		key     string
		minutes float64
	}{{"rolling5h", 300}, {"weekly7d", usageWeekMinutes}} {
		value := body.Get("windows." + window.key)
		if !value.IsObject() || !value.Get("usedFraction").Exists() {
			continue
		}
		result.windows = append(result.windows, coreauth.UsageWindow{UsedPercent: value.Get("usedFraction").Float() * 100,
			WindowMinutes: window.minutes, ResetAt: usageTime(value.Get("resetsAt"))})
	}
	return result
}

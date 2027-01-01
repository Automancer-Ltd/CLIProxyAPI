package management

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gjson "github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	devinauth "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/devin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// A polled Claude account must rank on its weekly reset, and keep that rank after
// a restart instead of falling back to "unknown" until it serves a request.
func TestUsageRefreshSurvivesRestart(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "")
	now := time.Now()
	weeklyReset := now.Add(72 * time.Hour).Truncate(time.Second)
	fixture := gjson.Parse(fmt.Sprintf(`{"five_hour":{"utilization":12.5,"resets_at":%q},"seven_day":{"utilization":40,"resets_at":%q},
		"limits":[{"kind":"weekly_scoped","group":"weekly","percent":5,"resets_at":%q,"scope":{"model":{"display_name":"Fable"}}}]}`,
		now.Add(2*time.Hour).Format(time.RFC3339), weeklyReset.Format(time.RFC3339), weeklyReset.Format(time.RFC3339)))

	calls := 0
	original := usageFetchers["claude"]
	t.Cleanup(func() { usageFetchers["claude"] = original })
	usageFetchers["claude"] = func(_ context.Context, _ *http.Client, _ *coreauth.Auth, token string) (usageResult, error) {
		calls++
		if token != "access" {
			t.Errorf("token = %q, want the credential's access token", token)
		}
		return parseClaudeUsage(fixture), nil
	}

	cfg := &config.Config{AuthDir: t.TempDir()}
	cfg.Routing.UsageRefresh.Interval = "10m"
	newHandler := func() (*Handler, *coreauth.Manager) {
		manager := coreauth.NewManager(nil, nil, nil)
		if _, errRegister := manager.Register(context.Background(), &coreauth.Auth{
			ID: "claude-a.json", Provider: "claude", Metadata: map[string]any{"access_token": "access"},
		}); errRegister != nil {
			t.Fatalf("register: %v", errRegister)
		}
		return NewHandlerWithoutConfigFilePath(cfg, manager), manager
	}
	assertStanding := func(manager *coreauth.Manager) {
		t.Helper()
		auth, _ := manager.GetByID("claude-a.json")
		if auth.Disabled {
			t.Fatal("reading usage must not disable an account")
		}
		resetAt, used, spent := coreauth.ConsumeFirstStanding(auth, now)
		if !resetAt.Equal(weeklyReset) || math.Abs(used-40) > 0.001 || spent {
			t.Fatalf("standing = (%v, %v, %v), want (%v, 40, false)", resetAt, used, spent, weeklyReset)
		}
	}

	h, manager := newHandler()
	h.refreshUsage(context.Background(), now)
	if calls != 1 {
		t.Fatalf("usage polls = %d, want 1", calls)
	}
	assertStanding(manager)
	auth, _ := manager.GetByID("claude-a.json")
	windows, _ := h.usageEntry(auth)["windows"].([]coreauth.UsageWindow)
	if len(windows) != 3 || windows[2].Label != "Fable only" {
		t.Fatalf("windows = %+v, want 5h, weekly and the Fable-only limit", windows)
	}

	// Restart: a new handler and manager read the snapshot without polling again.
	h, manager = newHandler()
	h.refreshUsage(context.Background(), now.Add(time.Minute))
	if calls != 1 {
		t.Fatalf("usage polls after restart = %d, want still 1", calls)
	}
	assertStanding(manager)
}

func TestUsageParsersReadProviderShapes(t *testing.T) {
	quota := coreauth.QuotaState{}
	codex := parseCodexUsage(gjson.Parse(`{"plan_type":"pro","rate_limit":{
		"primary_window":{"used_percent":12,"limit_window_seconds":18000,"reset_at":4102444800},
		"secondary_window":{"used_percent":30,"limit_window_seconds":604800,"reset_at":4102531200}},
		"credits":{"has_credits":true,"unlimited":false,"balance":"61147.3537315000"}}`))
	quota.ObserveResponseHeadersForProvider("codex", codex.headers, time.Now())
	if got := coreauth.QuotaUsageWindows(quota); codex.plan != "pro" || len(got) != 2 || got[0].UsedPercent != 12 || got[1].WindowMinutes != 10080 {
		t.Fatalf("codex = %q %+v", codex.plan, got)
	}
	if codex.balance == nil || *codex.balance != (usageBalance{Left: 61147.3537315, Currency: "credits"}) {
		t.Fatalf("codex credit balance = %+v", codex.balance)
	}

	devin := coreauth.QuotaUsageWindows(coreauth.QuotaState{Signals: map[string]string{
		"daily_quota_remaining_percent": "75%", "daily_quota_reset_at": "2099-12-31T00:00:00Z",
		"weekly_quota_remaining_percent": "40%", "weekly_quota_reset_at": "2100-01-01T00:00:00Z"}})
	if len(devin) != 2 || devin[0].UsedPercent != 25 || devin[1].UsedPercent != 60 || devin[1].ResetAt.IsZero() {
		t.Fatalf("devin = %+v", devin)
	}

	for _, tc := range []struct {
		name   string
		result usageResult
		plan   string
		want   []coreauth.UsageWindow
	}{
		{"kimi pools", parseKimiUsage(gjson.Parse(`{"user":{"membership":{"level":"LEVEL_INTERMEDIATE"}},
			"usages":{"limit_5h":{"used_ratio":0.25,"reset_time":"2100-01-01T00:00:00Z"},"limit_7d":{"used_ratio":0.5}}}`)),
			"Allegretto", []coreauth.UsageWindow{{UsedPercent: 25, WindowMinutes: 300, ResetAt: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)}, {UsedPercent: 50, WindowMinutes: 10080}}},
		{"kimi counts", parseKimiUsage(gjson.Parse(`{"usage":{"limit":"100","used":"40"},
			"limits":[{"window":{"duration":5,"timeUnit":"TIME_UNIT_HOUR"},"detail":{"limit":200,"remaining":180}}]}`)),
			"", []coreauth.UsageWindow{{UsedPercent: 40, WindowMinutes: 10080}, {UsedPercent: 10, WindowMinutes: 300}}},
		{"grok", parseXAIUsage(gjson.Parse(`{"config":{"creditUsagePercent":55,"subscriptionTier":"Ultra",
			"currentPeriod":{"start":"2100-01-01T00:00:00Z","end":"2100-01-08T00:00:00Z"}}}`)),
			"Ultra", []coreauth.UsageWindow{{UsedPercent: 55, WindowMinutes: 10080, ResetAt: time.Date(2100, 1, 8, 0, 0, 0, 0, time.UTC)}}},
		{"antigravity", parseAntigravityUsage(gjson.Parse(`{"response":{"groups":[{"displayName":"Gemini","buckets":[
			{"bucketId":"gemini-5h","remainingFraction":0.75},{"window":"weekly","remaining":{"remainingFraction":1}},{"bucketId":"x","disabled":true,"remainingFraction":0}]}]}}`)),
			"", []coreauth.UsageWindow{{Label: "Gemini", UsedPercent: 25, WindowMinutes: 300}, {Label: "Gemini", WindowMinutes: 10080}}},
		// agy usage --json (1.5.31) nests the same groups under command.data in snake_case.
		// The retired Claude and GPT pool is not reported (t42450).
		{"antigravity agy usage --json", parseAntigravityUsage(gjson.Parse(`{"command":{"data":{"groups":[
			{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.25399550795555115,"reset_time":"2026-12-20T20:33:43Z"},
			{"id":"gemini-5h","window":"5h","remaining_fraction":0.9646050930023193,"reset_time":"2026-12-16T02:01:09Z"}]},
			{"name":"Claude and GPT models","buckets":[{"id":"3p-weekly","window":"weekly","remaining_fraction":0.70384681224823,"reset_time":"2026-12-21T14:03:46Z"},
			{"id":"3p-5h","window":"5h","remaining_fraction":1}]}]}}}`)),
			"", []coreauth.UsageWindow{
				{Label: "Gemini Models", UsedPercent: 74.60044920444489, WindowMinutes: 10080, ResetAt: time.Date(2026, 12, 20, 20, 33, 43, 0, time.UTC)},
				{Label: "Gemini Models", UsedPercent: 3.5394906997680664, WindowMinutes: 300, ResetAt: time.Date(2026, 12, 16, 2, 1, 9, 0, time.UTC)}}},
		// A signed-out CLI, a missing binary and a stale body with no groups are an unknown reading.
		{"antigravity no reading", parseAntigravityUsage(gjson.Parse(`{"status":"ERROR","error":"Please sign in to view account usage."}`)),
			"", nil},
		{"devin", devinUsage(&devinauth.DevinUserStatus{Plan: "Max", DailyQuotaRemainingPercent: 75, DailyQuotaResetAt: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC), WeeklyQuotaRemainingPercent: 0}),
			"Max", []coreauth.UsageWindow{{UsedPercent: 25, WindowMinutes: 1440, ResetAt: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)}}},
		{"muse", parseMetaUsage(gjson.Parse(`{"subs_tier_name":"Muse Max","subs_usage":{
			"window":{"used_percent":96,"window_duration_mins":300,"resets_at":4102444800},"weekly":{"used_percent":40}}}`)),
			"Muse Max", []coreauth.UsageWindow{{UsedPercent: 96, WindowMinutes: 300, ResetAt: time.Unix(4102444800, 0).UTC()}, {UsedPercent: 40, WindowMinutes: 10080}}},
		// A plan name with no subs_usage is a current reply, not an empty reading: the
		// poll keeps the plan and reports no windows rather than inventing one (t29199).
		{"muse plan only", parseMetaUsage(gjson.Parse(`{"subs_tier_name":"Muse Code Max Usage"}`)),
			"Muse Code Max Usage", nil},
	} {
		if tc.result.plan != tc.plan || !usageWindowsEqual(tc.result.windows, tc.want) {
			t.Errorf("%s = %q %+v, want %q %+v", tc.name, tc.result.plan, tc.result.windows, tc.plan, tc.want)
		}
	}
}

func TestCompleteAccountUsageReadRejectsPartialWindows(t *testing.T) {
	codexAuth := &coreauth.Auth{Provider: "codex"}
	completeCodex := parseCodexUsage(gjson.Parse(`{"rate_limit":{"primary_window":{"used_percent":0,"reset_at":4102444800},"secondary_window":{"used_percent":20,"reset_at":4102531200}}}`))
	if !completeAccountUsageRead(codexAuth, completeCodex) {
		t.Fatal("complete Codex account usage read was rejected")
	}
	partialCodex := parseCodexUsage(gjson.Parse(`{"rate_limit":{"primary_window":{"used_percent":0,"reset_at":4102444800},"secondary_window":{"reset_at":4102531200}}}`))
	if completeAccountUsageRead(codexAuth, partialCodex) {
		t.Fatal("partial Codex account usage read was accepted")
	}
	// A Codex Pro login answers one weekly window with secondary_window null
	// (t47579): that explicit null is complete, while a missing key or a
	// null rate_limit is not.
	proCodex := parseCodexUsage(gjson.Parse(`{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":604800,"reset_at":4102444800},"secondary_window":null}}`))
	if !completeAccountUsageRead(codexAuth, proCodex) {
		t.Fatal("single-window Codex Pro read with null secondary was rejected")
	}
	missingSecondary := parseCodexUsage(gjson.Parse(`{"rate_limit":{"primary_window":{"used_percent":0,"reset_at":4102444800}}}`))
	if completeAccountUsageRead(codexAuth, missingSecondary) {
		t.Fatal("Codex read with secondary key missing was accepted")
	}
	noRateLimit := parseCodexUsage(gjson.Parse(`{"plan_type":"pro"}`))
	if completeAccountUsageRead(codexAuth, noRateLimit) {
		t.Fatal("Codex read with no rate_limit was accepted")
	}
	noReset := parseCodexUsage(gjson.Parse(`{"rate_limit":{"primary_window":{"used_percent":0},"secondary_window":null}}`))
	if completeAccountUsageRead(codexAuth, noReset) {
		t.Fatal("Codex window without a reset was accepted")
	}
	fullCodex := parseCodexUsage(gjson.Parse(`{"rate_limit":{"primary_window":{"used_percent":100,"reset_at":4102444800},"secondary_window":null}}`))
	if completeAccountUsageRead(codexAuth, fullCodex) {
		t.Fatal("full Codex window was accepted as open")
	}

	claudeAuth := &coreauth.Auth{Provider: "claude"}
	partialClaude := parseClaudeUsage(gjson.Parse(`{"five_hour":{"utilization":0,"resets_at":"2029-12-31T00:00:00Z"},"seven_day":{"resets_at":"2030-01-01T00:00:00Z"}}`))
	if completeAccountUsageRead(claudeAuth, partialClaude) {
		t.Fatal("partial Claude account usage read was accepted")
	}
	// A recorded idle Claude reply (five_hour 0% with resets_at null beside a
	// running weekly window) is complete and open; so is five_hour: null
	// beside a weekly window. A nonzero figure with no reset stays partial.
	idleClaude := parseClaudeUsage(gjson.Parse(`{"five_hour":{"utilization":0,"resets_at":null},"seven_day":{"utilization":40,"resets_at":"2029-12-31T00:00:00Z"}}`))
	if !completeAccountUsageRead(claudeAuth, idleClaude) {
		t.Fatal("Claude 0% five_hour with null reset was rejected")
	}
	nullClaude := parseClaudeUsage(gjson.Parse(`{"five_hour":null,"seven_day":{"utilization":40,"resets_at":"2029-12-31T00:00:00Z"}}`))
	if !completeAccountUsageRead(claudeAuth, nullClaude) {
		t.Fatal("Claude null five_hour beside weekly window was rejected")
	}
	missingSevenDay := parseClaudeUsage(gjson.Parse(`{"five_hour":{"utilization":0,"resets_at":null}}`))
	if completeAccountUsageRead(claudeAuth, missingSevenDay) {
		t.Fatal("Claude read with seven_day missing was accepted")
	}
	nonzeroNoReset := parseClaudeUsage(gjson.Parse(`{"five_hour":{"utilization":5,"resets_at":null},"seven_day":{"utilization":40,"resets_at":"2029-12-31T00:00:00Z"}}`))
	if completeAccountUsageRead(claudeAuth, nonzeroNoReset) {
		t.Fatal("Claude nonzero window with no reset was accepted")
	}
}

// Through the real parser and refresh path, a single-window Codex Pro read
// (secondary_window: null) after an early reset releases the credential
// cooldown; partial, full and stale-shaped reads keep it (t47579).
func TestUsageRefreshReleasesCredentialQuotaAfterEarlyReset(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "")
	for _, tc := range []struct {
		name      string
		provider  string
		body      string
		fetcher   string
		wantClear bool
	}{
		{
			name:     "codex pro null secondary releases",
			provider: "codex", fetcher: "codex", wantClear: true,
			body: `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":604800,"reset_at":4102444800},"secondary_window":null}}`,
		},
		{
			name:     "codex missing secondary keeps",
			provider: "codex", fetcher: "codex",
			body: `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":604800,"reset_at":4102444800}}}`,
		},
		{
			name:     "codex full window keeps",
			provider: "codex", fetcher: "codex",
			body: `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":100,"limit_window_seconds":604800,"reset_at":4102444800},"secondary_window":null}}`,
		},
		{
			name:     "claude idle five hour releases",
			provider: "claude", fetcher: "claude", wantClear: true,
			body: `{"five_hour":{"utilization":0,"resets_at":null},"seven_day":{"utilization":40,"resets_at":"2100-01-01T00:00:00Z"}}`,
		},
		{
			name:     "claude partial keeps",
			provider: "claude", fetcher: "claude",
			body: `{"five_hour":{"resets_at":"2100-01-01T00:00:00Z"},"seven_day":{"utilization":40,"resets_at":"2100-01-01T00:00:00Z"}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC().Truncate(time.Second)
			observedAt := now.Add(-time.Hour)
			blockedUntil := now.Add(24 * time.Hour)
			// The blocked reset sits before every reset the read declares, so
			// only a complete, open read can have moved it later.
			if tc.provider == "claude" {
				blockedUntil = time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
			}
			original := usageFetchers[tc.fetcher]
			t.Cleanup(func() { usageFetchers[tc.fetcher] = original })
			body := gjson.Parse(tc.body)
			usageFetchers[tc.fetcher] = func(context.Context, *http.Client, *coreauth.Auth, string) (usageResult, error) {
				if tc.provider == "claude" {
					return parseClaudeUsage(body), nil
				}
				return parseCodexUsage(body), nil
			}
			cfg := &config.Config{AuthDir: t.TempDir()}
			cfg.Routing.UsageRefresh.Interval = "10m"
			manager := coreauth.NewManager(nil, nil, nil)
			id := tc.fetcher + "-pro.json"
			if _, errRegister := manager.Register(context.Background(), &coreauth.Auth{
				ID: id, Provider: tc.provider, Metadata: map[string]any{"access_token": "access"},
				Quota:       coreauth.QuotaState{Exceeded: true, Reason: "credential_quota", NextRecoverAt: blockedUntil, ObservedAt: observedAt},
				ModelStates: map[string]*coreauth.ModelState{"model": {Quota: coreauth.QuotaState{Exceeded: true, Reason: "quota", NextRecoverAt: blockedUntil.Add(24 * time.Hour)}}},
			}); errRegister != nil {
				t.Fatalf("register: %v", errRegister)
			}
			h := NewHandlerWithoutConfigFilePath(cfg, manager)
			h.refreshUsage(context.Background(), now)
			current, _ := manager.GetByID(id)
			if tc.wantClear && current.Quota.Reason == "credential_quota" {
				t.Fatalf("credential_quota kept after complete open read: %+v windows=%+v", current.Quota, h.usage.get(id).Windows)
			}
			if !tc.wantClear && current.Quota.Reason != "credential_quota" {
				t.Fatalf("credential_quota cleared by incomplete/full read: %+v", current.Quota)
			}
			if current.ModelStates["model"].Quota.Reason != "quota" {
				t.Fatalf("independent model quota changed: %+v", current.ModelStates["model"].Quota)
			}
		})
	}
}

// usageWindowsEqual compares windows field by field. Used percent is compared
// to a tolerance because a remaining fraction's complement does not round-trip
// through Sprint of a hand-written literal (agy usage --json fractions).
func usageWindowsEqual(got, want []coreauth.UsageWindow) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i].Label != want[i].Label || got[i].WindowMinutes != want[i].WindowMinutes || !got[i].ResetAt.Equal(want[i].ResetAt) {
			return false
		}
		if diff := got[i].UsedPercent - want[i].UsedPercent; diff > 1e-9 || diff < -1e-9 {
			return false
		}
	}
	return true
}

// A Devin poll that reads an exhausted weekly window makes the account spent for the
// router, not only on the dashboard, and that survives a restart (t15619).
func TestUsageRefreshDevinExhaustedWindowIsSpent(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "")
	now := time.Now()
	weeklyReset := now.Add(48 * time.Hour).UTC().Truncate(time.Second)
	original := usageFetchers["devin"]
	t.Cleanup(func() { usageFetchers["devin"] = original })
	usageFetchers["devin"] = func(context.Context, *http.Client, *coreauth.Auth, string) (usageResult, error) {
		return devinUsage(&devinauth.DevinUserStatus{Plan: "Pro", DailyQuotaRemainingPercent: 100,
			DailyQuotaResetAt: now.Add(12 * time.Hour).UTC(), WeeklyQuotaResetAt: weeklyReset}), nil
	}
	cfg := &config.Config{AuthDir: t.TempDir()}
	cfg.Routing.UsageRefresh.Interval = "10m"
	for _, at := range []time.Time{now, now.Add(time.Minute)} { // the second pass is a restart
		manager := coreauth.NewManager(nil, nil, nil)
		if _, errRegister := manager.Register(context.Background(), &coreauth.Auth{
			ID: "devin-a.json", Provider: "devin", Metadata: map[string]any{"session_token": "devin-session-token$x"},
		}); errRegister != nil {
			t.Fatalf("register: %v", errRegister)
		}
		h := NewHandlerWithoutConfigFilePath(cfg, manager)
		h.refreshUsage(context.Background(), at)
		auth, _ := manager.GetByID("devin-a.json")
		if _, used, spent := coreauth.ConsumeFirstStanding(auth, now); !spent || used != 100 {
			t.Fatalf("standing at %v = used %v spent %v; want 100 and spent", at, used, spent)
		}
		if plan := h.usageEntry(auth)["plan"]; plan != "Pro" {
			t.Fatalf("plan = %v, want the polled Pro", plan)
		}
	}
}

// The Muse poll asks the way the current client does: an empty body and the API
// version. The token stays in the Authorization header only (t29199).
func TestMetaUsagePollUsesCurrentClientRequest(t *testing.T) {
	var gotBody, gotVersion, gotAgent, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		gotBody, gotVersion, gotAgent, gotAuth = string(data), r.Header.Get("x-api-version"), r.Header.Get("User-Agent"), r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"subs_tier_name":"Muse Code Max Usage","subs_usage":{"window":{"used_percent":4,"window_duration_mins":300,"resets_at":4102444800},"weekly":{"used_percent":99,"resets_at":4103049600}}}`))
	}))
	defer server.Close()

	original := metaUsageURL
	metaUsageURL = server.URL
	t.Cleanup(func() { metaUsageURL = original })
	result, err := usageFetchers["meta"](context.Background(), server.Client(), nil, "dca:test")
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if gotBody != "{}" || gotVersion != "1.0.0" || strings.Contains(gotAgent, "1.0.2") || gotAuth != "Bearer dca:test" {
		t.Fatalf("request body %q version %q agent %q auth %q", gotBody, gotVersion, gotAgent, gotAuth)
	}
	if result.plan != "Muse Code Max Usage" || len(result.windows) != 2 || result.windows[0].UsedPercent != 4 || result.windows[1].UsedPercent != 99 {
		t.Fatalf("result = %q %+v", result.plan, result.windows)
	}
}

// API keys from the config file are polled by the service their base URL names;
// a Claude or Codex API key is never sent to a login's usage endpoint.
// The retired DeepSeek direct, CommandCode, Z.ai, Qwen Cloud and Mistral hosts
// get no usage probe, so no upstream call is made for them (t39210, t40997, t41007).
func TestUsageKindMatchesAPIKeysByBaseURL(t *testing.T) {
	for base, want := range map[string]string{
		"https://api.deepseek.com/v1":                                 "", // retired: no allowance probe returns
		"https://api.commandcode.ai/provider/v1":                      "",
		"https://api.z.ai/api/coding/paas/v4":                         "",
		"https://open.bigmodel.cn/api/coding/paas/v4":                 "",
		"https://token-plan.maas.qwencloudapi.com/compatible-mode/v1": "",
		"https://opencode.ai/zen/go/v1":                               "opencode-go",
		"https://api.fireworks.ai/inference/v1":                       "fireworks",
		"https://cloud.stencil.so/v1":                                 "stencil",
		"https://api.mistral.ai/v1":                                   "", // retired: no allowance probe returns
		"https://opencode.ai/zen/v1":                                  "",
		"http://automancer-vps:8100/v1":                               "",
		"":                                                            "",
	} {
		auth := &coreauth.Auth{Provider: "openai-compatible-x", Attributes: map[string]string{"source": "config:x[1]", "base_url": base}}
		if got := usageKind(auth); got != want {
			t.Errorf("usageKind(%q) = %q, want %q", base, got, want)
		}
	}
	claudeKey := &coreauth.Auth{Provider: "claude", Attributes: map[string]string{"source": "config:claude[1]"}}
	if got := usageKind(claudeKey); got != "" {
		t.Errorf("claude API key kind = %q, want none", got)
	}
}

// Banked resets only arrive with a poll, so the Codex account that is always
// serving traffic (the one spent next) must still be polled hourly.
func TestUsageRefreshPollsBusyCodexHourly(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "")
	now := time.Now()
	expires := now.Add(10 * 24 * time.Hour).Truncate(time.Second)
	calls := 0
	original := usageFetchers["codex"]
	t.Cleanup(func() { usageFetchers["codex"] = original })
	usageFetchers["codex"] = func(context.Context, *http.Client, *coreauth.Auth, string) (usageResult, error) {
		calls++
		credits := gjson.Parse(fmt.Sprintf(`{"credits":[{"status":"available","expires_at":%q},{"status":"redeemed","expires_at":%q}],"available_count":1}`,
			expires.Format(time.RFC3339), expires.Format(time.RFC3339)))
		return usageResult{banked: parseCodexResetCredits(credits, now), bankedRead: true}, nil
	}
	cfg := &config.Config{AuthDir: t.TempDir()}
	cfg.Routing.UsageRefresh.Interval = "10m"
	manager := coreauth.NewManager(nil, nil, nil)
	if _, errRegister := manager.Register(context.Background(), &coreauth.Auth{
		ID: "codex-a.json", Provider: "codex", Metadata: map[string]any{"access_token": "access"},
	}); errRegister != nil {
		t.Fatalf("register: %v", errRegister)
	}
	h := NewHandlerWithoutConfigFilePath(cfg, manager)
	serve := func(at time.Time) {
		manager.ObserveQuota("codex-a.json", http.Header{"X-Codex-Primary-Used-Percent": {"10"}}, at)
	}

	serve(now)
	h.refreshUsage(context.Background(), now)
	serve(now.Add(19 * time.Minute))
	h.refreshUsage(context.Background(), now.Add(20*time.Minute))
	if calls != 1 {
		t.Fatalf("polls within the hour = %d, want 1", calls)
	}
	serve(now.Add(60 * time.Minute))
	h.refreshUsage(context.Background(), now.Add(61*time.Minute))
	if calls != 2 {
		t.Fatalf("polls after an hour of traffic = %d, want 2", calls)
	}
	auth, _ := manager.GetByID("codex-a.json")
	banked, _ := h.usageEntry(auth)["banked_resets"].([]usageCredit)
	if len(banked) != 1 || !banked[0].ExpiresAt.Equal(expires) {
		t.Fatalf("banked resets = %+v, want the one available credit", banked)
	}
}

func TestUsageParsersReadAPIKeyProviders(t *testing.T) {
	now := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		result usageResult
		plan   string
		want   []coreauth.UsageWindow
	}{
		{"opencode go", parseOpenCodeGoUsage(gjson.Parse(`{"usage":{"rolling":{"percent":3,"resetInSec":18000},
			"weekly":{"percent":1,"resetInSec":266500},"monthly":{"percent":0}}}`), now),
			"", []coreauth.UsageWindow{{UsedPercent: 3, WindowMinutes: 300, ResetAt: now.Add(5 * time.Hour)},
				{UsedPercent: 1, WindowMinutes: 10080, ResetAt: now.Add(266500 * time.Second)}, {WindowMinutes: usageMonthMinutes}}},
	} {
		if tc.result.plan != tc.plan || fmt.Sprint(tc.result.windows) != fmt.Sprint(tc.want) {
			t.Errorf("%s = %q %+v, want %q %+v", tc.name, tc.result.plan, tc.result.windows, tc.plan, tc.want)
		}
	}
}

// usageRefreshExecutor refreshes a login to "fresh", or fails with refreshErr.
type usageRefreshExecutor struct {
	refreshRecordExecutor
	refreshErr error
}

func (e *usageRefreshExecutor) Refresh(ctx context.Context, auth *coreauth.Auth) (*coreauth.Auth, error) {
	e.refreshCnt.Add(1)
	if e.refreshErr != nil {
		return nil, e.refreshErr
	}
	auth.Metadata["access_token"] = "fresh"
	auth.Metadata["expired"] = time.Now().Add(time.Hour).Format(time.RFC3339)
	return auth, nil
}

// A usage endpoint can refuse an access token before it expires, and nothing
// else refreshes an idle login, so a 401 refreshes once and reads again. A
// refresh that is itself refused marks the login dead, which the estate's
// dead-login check pages on (t10411).
func TestUsageRefreshRefreshesTokenOnUnauthorized(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "")
	for _, tc := range []struct {
		name       string
		refreshErr error
		wantTokens []string
	}{
		{name: "refresh then retry", wantTokens: []string{"stale", "fresh"}},
		{name: "refresh refused", refreshErr: errors.New(`token refresh failed with status 400: {"error":"invalid_grant"}`), wantTokens: []string{"stale"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tokens []string
			original := usageFetchers["codex"]
			t.Cleanup(func() { usageFetchers["codex"] = original })
			usageFetchers["codex"] = func(_ context.Context, _ *http.Client, _ *coreauth.Auth, token string) (usageResult, error) {
				tokens = append(tokens, token)
				if token != "fresh" {
					return usageResult{}, usageHTTPError{status: http.StatusUnauthorized}
				}
				return usageResult{plan: "pro"}, nil
			}
			cfg := &config.Config{AuthDir: t.TempDir()}
			cfg.Routing.UsageRefresh.Interval = "10m"
			manager := coreauth.NewManager(nil, nil, nil)
			executor := &usageRefreshExecutor{refreshRecordExecutor: refreshRecordExecutor{provider: "codex"}, refreshErr: tc.refreshErr}
			manager.RegisterExecutor(executor)
			if _, errRegister := manager.Register(context.Background(), &coreauth.Auth{
				ID: "codex-a.json", Provider: "codex", Status: coreauth.StatusActive,
				Metadata: map[string]any{"access_token": "stale", "refresh_token": "refresh",
					"expired": time.Now().Add(24 * time.Hour).Format(time.RFC3339)},
			}); errRegister != nil {
				t.Fatalf("register: %v", errRegister)
			}
			h := NewHandlerWithoutConfigFilePath(cfg, manager)
			now := time.Now()

			h.refreshUsage(context.Background(), now)
			if fmt.Sprint(tokens) != fmt.Sprint(tc.wantTokens) {
				t.Fatalf("usage reads used tokens %v, want %v", tokens, tc.wantTokens)
			}
			if got := executor.refreshCnt.Load(); got != 1 {
				t.Fatalf("refreshes = %d, want 1", got)
			}
			auth, _ := manager.GetByID("codex-a.json")
			record := h.usage.get("codex-a.json")
			_, status, message, _ := reconcileAuthFileCooldownState(auth, now)
			if tc.refreshErr == nil {
				if record.Error != "" || record.Plan != "pro" || status != coreauth.StatusActive {
					t.Fatalf("after refresh: error %q, plan %q, status %q; want a good read and an active login", record.Error, record.Plan, status)
				}
				return
			}
			if record.Error == "" || !strings.Contains(record.Error, "HTTP 401") {
				t.Fatalf("usage error = %q, want the 401 and the failed refresh", record.Error)
			}
			// estate-hub-dead-login.sh reports status error with a message starting "unauthorized".
			if status != coreauth.StatusError || !strings.HasPrefix(message, "unauthorized") {
				t.Fatalf("login = (%q, %q), want a dead login (error, unauthorized...)", status, message)
			}
			// A dead login is not refreshed again on the next poll.
			h.refreshUsage(context.Background(), now.Add(11*time.Minute))
			if got := executor.refreshCnt.Load(); got != 1 {
				t.Fatalf("refreshes after the next poll = %d, want still 1", got)
			}
		})
	}
}

// Retrying a refused usage endpoint can ban an otherwise usable inference login.
func TestUsagePollBackoffPreservesReading(t *testing.T) {
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	for _, status := range []int{429, 503} {
		for _, jitter := range []float64{0, .5, 1} {
			record := usageRecord{Plan: "pro", FetchedAt: now.Add(-time.Hour), Windows: []coreauth.UsageWindow{{UsedPercent: 42}}}
			for attempt := 0; attempt < 10; attempt++ {
				record = usagePollFailure(record, usageHTTPError{status: status}, now, jitter)
				base := min(15*time.Minute*time.Duration(1<<min(attempt, 4)), 4*time.Hour)
				want := min(6*time.Hour, time.Duration(float64(base)*(1+jitter)))
				if !record.NextPollAt.Equal(now.Add(want)) {
					t.Fatalf("status %d attempt %d jitter %v: delay %v want %v", status, attempt, jitter, record.NextPollAt.Sub(now), want)
				}
				if record.Plan != "pro" || record.Windows[0].UsedPercent != 42 || !record.FetchedAt.Equal(now.Add(-time.Hour)) || record.PollStopped {
					t.Fatalf("lost reading: %+v", record)
				}
			}
		}
	}
	for _, value := range []string{"28800", now.Add(8 * time.Hour).Format(http.TimeFormat)} {
		record := usagePollFailure(usageRecord{}, usageHTTPError{status: 429, retryAfter: value}, now, 0)
		if !record.NextPollAt.Equal(now.Add(8 * time.Hour)) {
			t.Fatalf("Retry-After %q ignored: %v", value, record.NextPollAt)
		}
	}
	for _, value := range []string{"", "nonsense", "-30", now.Add(-time.Hour).Format(http.TimeFormat)} {
		if got := usageRetryAfter(value, now); !got.IsZero() {
			t.Fatalf("malformed/past Retry-After %q accepted: %v", value, got)
		}
	}
	if usageNormalJitter("one", time.Hour) == usageNormalJitter("two", time.Hour) {
		t.Fatal("accounts not staggered")
	}
}

func TestUsageTerminalSuppressionAndRecovery(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "")
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	original := usageFetchers["claude"]
	t.Cleanup(func() { usageFetchers["claude"] = original })
	calls := 0
	usageFetchers["claude"] = func(context.Context, *http.Client, *coreauth.Auth, string) (usageResult, error) {
		calls++
		return usageResult{}, usageHTTPError{status: 401}
	}
	cfg := &config.Config{AuthDir: t.TempDir()}
	cfg.Routing.UsageRefresh.Interval = "10m"
	manager := coreauth.NewManager(nil, nil, nil)
	a, err := manager.Register(context.Background(), &coreauth.Auth{ID: "dead", Provider: "claude", Metadata: map[string]any{"access_token": "old"}})
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandlerWithoutConfigFilePath(cfg, manager)
	h.refreshUsage(context.Background(), now)
	first := calls
	if first == 0 || !h.usage.get(a.ID).PollStopped {
		t.Fatal("401 did not stop polls")
	}
	h.refreshUsage(context.Background(), now.Add(24*time.Hour))
	if calls != first {
		t.Fatal("terminal 401 polled again")
	}
	// The stop survives a process restart.
	h = NewHandlerWithoutConfigFilePath(cfg, manager)
	h.refreshUsage(context.Background(), now.Add(48*time.Hour))
	if calls != first {
		t.Fatal("restart retried terminal login")
	}
	a, _ = manager.GetByID(a.ID)
	a.Metadata["access_token"] = "replacement"
	a.LastError = nil
	a.StatusMessage = ""
	a.Status = coreauth.StatusActive
	if _, err = manager.Update(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	h.refreshUsage(context.Background(), now.Add(49*time.Hour))
	if calls == first {
		t.Fatal("replacement credential did not recover polling")
	}
}

func TestUsageRequestCapturesRetryAfter(t *testing.T) {
	for _, status := range []int{429, 503} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "7200")
			w.WriteHeader(status)
		}))
		_, err := usageRequest(context.Background(), server.Client(), http.MethodGet, server.URL, nil, nil)
		server.Close()
		var response usageHTTPError
		if !errors.As(err, &response) || response.retryAfter != "7200" || response.status != status {
			t.Fatalf("lost response metadata: %v", err)
		}
	}
}
func TestDisabledUsageNotPolled(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "")
	original := usageFetchers["claude"]
	t.Cleanup(func() { usageFetchers["claude"] = original })
	calls := 0
	usageFetchers["claude"] = func(context.Context, *http.Client, *coreauth.Auth, string) (usageResult, error) {
		calls++
		return usageResult{}, nil
	}
	cfg := &config.Config{AuthDir: t.TempDir()}
	cfg.Routing.UsageRefresh.Interval = "10m"
	manager := coreauth.NewManager(nil, nil, nil)
	a, err := manager.Register(context.Background(), &coreauth.Auth{ID: "disabled", Provider: "claude", Disabled: true, Metadata: map[string]any{"access_token": "same"}})
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandlerWithoutConfigFilePath(cfg, manager)
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	h.refreshUsage(context.Background(), now)
	if calls != 0 {
		t.Fatal("disabled credential was polled")
	}
	a.Disabled = false
	a.Status = coreauth.StatusActive
	if _, err = manager.Update(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	h.refreshUsage(context.Background(), now.Add(time.Minute))
	if calls != 1 {
		t.Fatal("explicit re-enable did not recover polling")
	}
}

func TestParseClaudeGrantsBanksOneResetPerRemainingReset(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	body := gjson.Parse(`{"cedar_ember":{"grants":[
		{"label":"Weekly","resets_left":2,"ends_at":"2026-12-05T00:00:00Z","type":"weekly"},
		{"label":"Full","resets_left":1,"ends_at":"2026-12-01T00:00:00Z","type":"full"},
		{"label":"Spent","resets_left":0,"ends_at":"2026-12-09T00:00:00Z"},
		{"label":"Lapsed","resets_left":1,"ends_at":"2026-11-01T00:00:00Z"}]}}`)
	got := parseClaudeGrants(body, now)
	if len(got) != 3 || got[0].Label != "Full" || got[1].Label != "Weekly" || got[2].Label != "Weekly" {
		t.Fatalf("grants = %+v, want Full then Weekly twice", got)
	}
}

func TestParseClaudeGrantsKeepsIDAndUsability(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	body := gjson.Parse(`{"cedar_ember":{"grants":[
		{"id":"launch-fable","label":"Launch","resets_left":2,"ends_at":"2027-03-09T07:59:00+00:00","usable_now":true},
		{"id":"weekly","label":"Weekly","resets_left":1,"ends_at":"2027-01-01T00:00:00Z","usable_now":false,"unavailable_reason":"window not spent"},
		{"id":"quiet","label":"Quiet","resets_left":1}]}}`)
	got := parseClaudeGrants(body, now)
	if len(got) != 4 {
		t.Fatalf("grants = %+v, want 4", got)
	}
	weekly, launch, quiet := got[0], got[1], got[3]
	if weekly.ID != "weekly" || weekly.UsableNow == nil || *weekly.UsableNow || weekly.UnavailableReason != "window not spent" {
		t.Fatalf("weekly = %+v", weekly)
	}
	if launch.ID != "launch-fable" || got[2].ID != "launch-fable" || launch.UsableNow == nil || !*launch.UsableNow || launch.UnavailableReason != "" {
		t.Fatalf("launch = %+v, %+v", launch, got[2])
	}
	if quiet.ID != "quiet" || quiet.UsableNow != nil {
		t.Fatalf("quiet = %+v, want no usability when Anthropic gives none", quiet)
	}
}

func TestUsageClaudeUserAgentFallsBack(t *testing.T) {
	if got := usageClaudeUserAgent(context.Background()); got != usageClaudeFallbackUserAgent {
		t.Fatalf("empty baseline = %q", got)
	}
	ctx := context.WithValue(context.Background(), usageUserAgentKey{}, "claude-cli/9.9.9 (external, cli)")
	if got := usageClaudeUserAgent(ctx); got != "claude-cli/9.9.9 (external, cli)" {
		t.Fatalf("baseline = %q", got)
	}
}

// Fireworks Nexus usage comes from the API key itself: account, user, then
// nexusPlanUsage. The ids are cached, so a later poll is one call (t42450).
func TestFireworksNexusUsageByAPI(t *testing.T) {
	var paths []string
	var badAuth bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer fw-test" {
			badAuth = true
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/accounts":
			_, _ = w.Write([]byte(`{"accounts":[{"name":"accounts/acme","displayName":"Acme"}]}`))
		case "/v1/accounts/acme/users":
			_, _ = w.Write([]byte(`{"users":[{"name":"accounts/acme/users/bot","serviceAccount":true},{"name":"accounts/acme/users/owner","serviceAccount":false}]}`))
		case "/v1/accounts/acme/users/owner/nexusPlanUsage":
			_, _ = w.Write([]byte(`{"monthly":{"startTime":"2026-12-09T00:00:00Z","endTime":"2027-01-09T00:00:00Z","usedPercent":20.13},
				"rollingWindow":{"startTime":"2026-12-21T13:21:59Z","endTime":"2026-12-21T18:21:59Z","usedPercent":4.94},"overageStatus":"OVERAGE_STATUS_ACTIVE"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	original := fireworksAPIBase
	fireworksAPIBase = server.URL
	t.Cleanup(func() { fireworksAPIBase = original; fireworksNexusPaths.Clear() })

	auth := &coreauth.Auth{ID: "fireworks-test", Attributes: map[string]string{"source": "config:fireworks-nexus[1]", "base_url": "https://api.fireworks.ai/inference/v1"}}
	want := []coreauth.UsageWindow{
		{UsedPercent: 20.13, WindowMinutes: 31 * 24 * 60, ResetAt: time.Date(2027, 1, 9, 0, 0, 0, 0, time.UTC)},
		{UsedPercent: 4.94, WindowMinutes: 300, ResetAt: time.Date(2026, 12, 21, 18, 21, 59, 0, time.UTC)},
	}
	for poll := 1; poll <= 2; poll++ {
		result, err := usageFetchers[usageKind(auth)](context.Background(), server.Client(), auth, "fw-test")
		if err != nil {
			t.Fatalf("poll %d: %v", poll, err)
		}
		if result.plan != "" || fmt.Sprint(result.windows) != fmt.Sprint(want) {
			t.Fatalf("poll %d = %q %+v, want %+v", poll, result.plan, result.windows, want)
		}
	}
	if badAuth {
		t.Fatal("a request did not carry the API key as Bearer")
	}
	if got := strings.Join(paths, " "); got != "/v1/accounts /v1/accounts/acme/users /v1/accounts/acme/users/owner/nexusPlanUsage /v1/accounts/acme/users/owner/nexusPlanUsage" {
		t.Fatalf("requests = %s, want discovery once then one call per poll", got)
	}
}

// The Stencil omp pass is read from /v1/usage with the hub's own user agent:
// rolling 5-hour and weekly windows from used fractions, and the plan name (t42450).
func TestStencilUsage(t *testing.T) {
	var agent, authz string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agent, authz = r.Header.Get("User-Agent"), r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"plan":{"status":"active","tier":"t2","name":"Pro","interval":"3m","periodEnd":1805411918,"exempt":false},
			"windows":{"rolling5h":{"usedFraction":0.0055,"resetsAt":1797888738,"state":"ok"},"weekly7d":{"usedFraction":0.3142,"resetsAt":1798299022,"state":"ok"}},
			"resets":{"available":0},"pollAfter":15}`))
	}))
	defer server.Close()
	original := stencilUsageURL
	stencilUsageURL = server.URL
	t.Cleanup(func() { stencilUsageURL = original })

	auth := &coreauth.Auth{ID: "stencil-test", Attributes: map[string]string{"source": "config:stencil[1]", "base_url": "https://cloud.stencil.so/v1"}}
	result, err := usageFetchers[usageKind(auth)](context.Background(), server.Client(), auth, "sk-omp-test")
	if err != nil {
		t.Fatal(err)
	}
	if authz != "Bearer sk-omp-test" || !strings.HasPrefix(agent, "CLIProxyAPI/") {
		t.Fatalf("authorization %q agent %q", authz, agent)
	}
	if result.plan != "Pro" || len(result.windows) != 2 ||
		math.Abs(result.windows[0].UsedPercent-0.55) > 1e-9 || result.windows[0].WindowMinutes != 300 || result.windows[0].ResetAt.Unix() != 1797888738 ||
		math.Abs(result.windows[1].UsedPercent-31.42) > 1e-9 || result.windows[1].WindowMinutes != usageWeekMinutes || result.windows[1].ResetAt.Unix() != 1798299022 {
		t.Fatalf("result = %q %+v", result.plan, result.windows)
	}
}

// The usage listing shows when a Claude seat was signed in and when its
// grant runs out, from dates recorded at sign-in. A seat with none recorded
// reads as unknown: CreatedAt is the login file's modification time, which
// every refresh rewrites, so falling back to it invented a fresh sign-in
// at each renewal and silenced the expiry warning (live on 24 Dec 2026).
func TestClaudeLoginDatesUnknownUntilRecorded(t *testing.T) {
	signedIn := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	// A file-backed seat whose file time is newer than its sign-in.
	auth := &coreauth.Auth{ID: "claude-seat.json", Provider: "claude", CreatedAt: signedIn.Add(30 * 24 * time.Hour),
		Metadata: map[string]any{"email": "seat@example.com"}}
	if _, _, ok := claudeLoginDates(auth); ok {
		t.Fatal("login dates reported for a seat with no recorded grant")
	}
	h := &Handler{}
	if entry := h.usageEntry(auth); entry["login_granted_at"] != nil || entry["login_expires_at"] != nil {
		t.Fatalf("usage entry invents login dates: %#v", entry)
	}
	// Once recorded, the grant dates are shown as recorded.
	auth.Metadata["login_granted_at"] = signedIn.Format(time.RFC3339)
	auth.Metadata["login_expires_at"] = signedIn.Add(27 * 24 * time.Hour).Format(time.RFC3339)
	auth.Metadata["refresh_token_expires_in"] = float64(27 * 24 * 3600)
	granted, expires, ok := claudeLoginDates(auth)
	if !ok || !granted.Equal(signedIn) || !expires.Equal(signedIn.Add(27*24*time.Hour)) {
		t.Fatalf("recorded login dates = (%v, %v, %v), want the recorded grant", granted, expires, ok)
	}
	entry := h.usageEntry(auth)
	if entry["login_granted_at"] == nil || entry["login_expires_at"] == nil {
		t.Fatalf("usage entry has no login dates: %#v", entry)
	}
	// A lone expiry is reported as-is, without guessing the sign-in.
	lone := &coreauth.Auth{ID: "claude-lone.json", Provider: "claude", CreatedAt: signedIn.Add(30 * 24 * time.Hour),
		Metadata: map[string]any{"login_expires_at": signedIn.Add(28 * 24 * time.Hour).Format(time.RFC3339)}}
	granted, expires, ok = claudeLoginDates(lone)
	if !ok || !granted.IsZero() || !expires.Equal(signedIn.Add(28*24*time.Hour)) {
		t.Fatalf("lone expiry dates = (%v, %v, %v), want unknown sign-in and the recorded expiry", granted, expires, ok)
	}
	if entry := h.usageEntry(lone); entry["login_granted_at"] != nil || entry["login_expires_at"] == nil {
		t.Fatalf("lone-expiry entry = %#v, want no granted date and the expiry", entry)
	}
	if _, _, ok := claudeLoginDates(&coreauth.Auth{ID: "codex-a.json", Provider: "codex", CreatedAt: signedIn}); ok {
		t.Fatal("login dates reported for a non-Claude credential")
	}
}

// A seat signed in before grant dates were recorded keeps no invented
// sign-in, but still gets an expiry bound for the warning: the last refresh
// plus the lifetime Anthropic reported. Once it is within three days the
// combined warning names it (the situation live on 24 Dec 2026).
func TestClaudeLoginDatesBoundExpiryWhenGrantUnrecorded(t *testing.T) {
	lastRefresh := time.Date(2026, 12, 24, 20, 39, 25, 0, time.UTC)
	bound := lastRefresh.Add(time.Duration(326521) * time.Second)
	auth := &coreauth.Auth{ID: "claude-legacy.json", Provider: "claude", Label: "Claude GDP Max 20",
		CreatedAt: lastRefresh.Add(30 * 24 * time.Hour),
		Metadata: map[string]any{
			"last_refresh":             lastRefresh.Format(time.RFC3339),
			"refresh_token_expires_in": 326521,
		}}
	granted, expires, ok := claudeLoginDates(auth)
	if !ok || !granted.IsZero() {
		t.Fatalf("dates = (%v, %v, %v), want unknown sign-in", granted, expires, ok)
	}
	if !expires.Equal(bound) {
		t.Fatalf("expiry = %v, want last refresh plus reported lifetime %v", expires, bound)
	}
	if entry := (&Handler{}).usageEntry(auth); entry["login_granted_at"] != nil || entry["login_expires_at"] == nil {
		t.Fatalf("entry = %#v, want no granted date and the bound expiry", entry)
	}
	// Within three days of the bound the combined warning names the seat.
	now := bound.Add(-2 * 24 * time.Hour)
	warning := claudeLoginExpiryWarning([]*coreauth.Auth{auth}, now)
	if !strings.Contains(warning, "Claude GDP Max 20") || !strings.Contains(warning, bound.Format(time.DateOnly)) {
		t.Fatalf("warning = %q, want the legacy seat named with its bound expiry", warning)
	}
	if warning := claudeLoginExpiryWarning([]*coreauth.Auth{auth}, now.Add(-25*time.Hour)); warning != "" {
		t.Fatalf("warning = %q, want silence more than three days out", warning)
	}
	// No reported lifetime means no bound: unknown stays unknown.
	bare := &coreauth.Auth{ID: "claude-bare.json", Provider: "claude",
		Metadata: map[string]any{"last_refresh": lastRefresh.Format(time.RFC3339)}}
	if _, _, ok := claudeLoginDates(bare); ok {
		t.Fatal("login dates reported without a recorded grant or reported lifetime")
	}
}

// One combined warning names every seat due within three days, and only those.
func TestClaudeLoginExpiryWarningNamesAllDueSeats(t *testing.T) {
	granted := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	seat := func(id string, expires time.Time) *coreauth.Auth {
		return &coreauth.Auth{ID: id, Provider: "claude", Label: id,
			Metadata: map[string]any{
				"login_granted_at": granted.Format(time.RFC3339),
				"login_expires_at": expires.Format(time.RFC3339),
			}}
	}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	warning := claudeLoginExpiryWarning([]*coreauth.Auth{
		seat("claude-a.json", now.Add(2*24*time.Hour)),
		seat("claude-b.json", now.Add(1*24*time.Hour)),
		seat("claude-c.json", now.Add(5*24*time.Hour)),
		seat("claude-d.json", now.Add(-time.Hour)),
	}, now)
	if !strings.Contains(warning, "claude-a.json") || !strings.Contains(warning, "claude-b.json") {
		t.Fatalf("warning = %q, want both due seats named", warning)
	}
	if strings.Contains(warning, "claude-c.json") || strings.Contains(warning, "claude-d.json") {
		t.Fatalf("warning = %q, want only seats due within 3 days", warning)
	}
	if claudeLoginExpiryWarning([]*coreauth.Auth{seat("claude-c.json", now.Add(5*24*time.Hour))}, now) != "" {
		t.Fatal("warning raised for a seat not due within 3 days")
	}
}

// A Claude refresh refused with invalid_grant marks the seat as needing
// sign-in at once, while its still-valid access token keeps serving.
func TestUsageRefreshClaudeRejectedRefreshRequiresSignInButServes(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "")
	original := usageFetchers["claude"]
	t.Cleanup(func() { usageFetchers["claude"] = original })
	usageFetchers["claude"] = func(_ context.Context, _ *http.Client, _ *coreauth.Auth, token string) (usageResult, error) {
		if token != "stale-access" {
			t.Errorf("usage read used token %q, want the stored access token", token)
		}
		return usageResult{}, usageHTTPError{status: http.StatusUnauthorized}
	}
	cfg := &config.Config{AuthDir: t.TempDir()}
	cfg.Routing.UsageRefresh.Interval = "10m"
	manager := coreauth.NewManager(nil, nil, nil)
	executor := &usageRefreshExecutor{refreshRecordExecutor: refreshRecordExecutor{provider: "claude"},
		refreshErr: errors.New(`token refresh failed with status 400: {"error":"invalid_grant","error_description":"Refresh token expired"}`)}
	manager.RegisterExecutor(executor)
	if _, errRegister := manager.Register(context.Background(), &coreauth.Auth{
		ID: "claude-simba.json", Provider: "claude", Status: coreauth.StatusActive,
		FileName: "claude-simba.json", Attributes: map[string]string{"path": "claude-simba.json"},
		Metadata: map[string]any{
			"access_token": "stale-access", "refresh_token": "refresh",
			"expired": time.Now().Add(24 * time.Hour).Format(time.RFC3339),
		},
	}); errRegister != nil {
		t.Fatalf("register: %v", errRegister)
	}
	h := NewHandlerWithoutConfigFilePath(cfg, manager)
	h.refreshUsage(context.Background(), time.Now())
	if got := executor.refreshCnt.Load(); got != 1 {
		t.Fatalf("refreshes = %d, want 1", got)
	}
	auth, _ := manager.GetByID("claude-simba.json")
	if !auth.RequiresSignIn {
		t.Fatalf("RequiresSignIn = false, want the rejected refresh to mark the seat at once")
	}
	if auth.Status != coreauth.StatusActive || auth.Unavailable {
		t.Fatalf("status = %q unavailable = %v, want the valid access token to keep serving", auth.Status, auth.Unavailable)
	}
	if auth.Metadata["access_token"] != "stale-access" {
		t.Fatalf("access token = %v, want the stored token kept", auth.Metadata["access_token"])
	}
	if !h.usage.get("claude-simba.json").PollStopped {
		t.Fatal("polls not stopped after the rejected refresh")
	}
	entry := h.buildAuthFileEntry(auth, authFileQuotaContext{v8: true})
	if entry == nil || entry["requires_sign_in"] != true {
		t.Fatalf("credential entry requires_sign_in = %v, want true", entry["requires_sign_in"])
	}
}

func TestUsageRenewalFailurePreservesRoutingAndHonestTimestamps(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "")
	now := time.Now().UTC().Truncate(time.Second)
	pollTime := now.Add(-6 * time.Hour)
	trafficTime := now.Add(-2 * time.Minute)
	expiry := now.Add(4 * 24 * time.Hour)
	resetAt := now.Add(6 * 24 * time.Hour)

	pollCalls := 0
	original := usageFetchers["codex"]
	t.Cleanup(func() { usageFetchers["codex"] = original })
	usageFetchers["codex"] = func(_ context.Context, _ *http.Client, _ *coreauth.Auth, token string) (usageResult, error) {
		pollCalls++
		switch token {
		case "valid-access-1":
			headers := make(http.Header)
			headers.Set("X-Codex-Primary-Used-Percent", "56")
			headers.Set("X-Codex-Primary-Window-Minutes", "10080")
			headers.Set("X-Codex-Primary-Reset-At", fmt.Sprintf("%d", resetAt.Unix()))
			return usageResult{plan: "pro", headers: headers}, nil
		case "fresh":
			headers := make(http.Header)
			headers.Set("X-Codex-Primary-Used-Percent", "61")
			headers.Set("X-Codex-Primary-Window-Minutes", "10080")
			headers.Set("X-Codex-Primary-Reset-At", fmt.Sprintf("%d", resetAt.Unix()))
			return usageResult{plan: "pro", headers: headers}, nil
		default:
			return usageResult{}, usageHTTPError{status: http.StatusServiceUnavailable}
		}
	}

	cfg := &config.Config{AuthDir: t.TempDir()}
	cfg.Routing.UsageRefresh.Interval = "10m"
	manager := coreauth.NewManager(nil, nil, nil)
	executor := &usageRefreshExecutor{refreshRecordExecutor: refreshRecordExecutor{provider: "codex"}}
	manager.RegisterExecutor(executor)
	h := NewHandlerWithoutConfigFilePath(cfg, manager)

	// 1. Unexpired invalidated refresh token: real refresh failure keeps the
	//    account active/in routing, exposes sign_in_required + access_token_expires_at,
	//    stops full polls without freshening fetched_at, and surfaces newer
	//    live-traffic quota_observed_at.
	unexpired := &coreauth.Auth{
		ID: "codex-auto-pro.json", Provider: "codex", Status: coreauth.StatusActive,
		FileName: "codex-auto-pro.json", Attributes: map[string]string{"path": "codex-auto-pro.json"},
		Metadata: map[string]any{
			"access_token":  "valid-access-1",
			"refresh_token": "dead-refresh-1",
			"expired":       expiry.Format(time.RFC3339),
		},
	}
	if _, err := manager.Register(context.Background(), unexpired); err != nil {
		t.Fatalf("register unexpired: %v", err)
	}
	h.refreshUsage(context.Background(), pollTime)
	if pollCalls != 1 {
		t.Fatalf("initial pollCalls = %d, want 1", pollCalls)
	}

	executor.refreshErr = errors.New(`token refresh failed with status 401: {"error":{"code":"refresh_token_invalidated","message":"Your refresh token has been invalidated. Please try signing in again."}}`)
	if _, err := manager.ForceRefreshAuth(context.Background(), "codex-auto-pro.json"); err == nil {
		t.Fatal("ForceRefreshAuth unexpectedly succeeded for invalidated refresh token")
	}

	// Live traffic updates quota headers to 59% hours after the last full poll.
	liveHeaders := make(http.Header)
	liveHeaders.Set("X-Codex-Primary-Used-Percent", "59")
	liveHeaders.Set("X-Codex-Primary-Window-Minutes", "10080")
	liveHeaders.Set("X-Codex-Primary-Reset-At", fmt.Sprintf("%d", resetAt.Unix()))
	manager.ObserveQuota("codex-auto-pro.json", liveHeaders, trafficTime)

	// Next refresher tick stops polling but does not freshen fetched_at.
	h.refreshUsage(context.Background(), now)
	if pollCalls != 1 {
		t.Fatalf("pollCalls after terminal refresh = %d, want still 1", pollCalls)
	}
	current, _ := manager.GetByID("codex-auto-pro.json")
	entry := h.buildAuthFileEntry(current, authFileQuotaContext{v8: true})
	usage := entry["usage"].(gin.H)
	if entry["status"] != coreauth.StatusActive || entry["unavailable"] != false {
		t.Fatalf("unexpired invalidated must keep serving: status=%v unavailable=%v", entry["status"], entry["unavailable"])
	}
	if entry["requires_sign_in"] != true || entry["next_action"] != "sign_in" || entry["renewal_state"] != coreauth.RenewalStateSignInRequired {
		t.Fatalf("unexpected renewal fields: requires_sign_in=%v next_action=%v renewal_state=%v", entry["requires_sign_in"], entry["next_action"], entry["renewal_state"])
	}
	if entry["access_token_expires_at"] != expiry.Format(time.RFC3339) {
		t.Fatalf("access_token_expires_at = %v, want %v", entry["access_token_expires_at"], expiry.Format(time.RFC3339))
	}
	if refErr, ok := entry["refresh_error"].(gin.H); !ok || refErr["code"] != "refresh_token_invalidated" || refErr["http_status"] != http.StatusUnauthorized {
		t.Fatalf("refresh_error = %#v, want refresh_token_invalidated / 401", entry["refresh_error"])
	}
	if fetched, ok := usage["fetched_at"].(time.Time); !ok || !fetched.Equal(pollTime) {
		t.Fatalf("usage.fetched_at = %v, want honest poll time %v", usage["fetched_at"], pollTime)
	}
	if observed, ok := usage["quota_observed_at"].(time.Time); !ok || !observed.Equal(trafficTime) {
		t.Fatalf("usage.quota_observed_at = %v, want %v", usage["quota_observed_at"], trafficTime)
	}
	if usage["poll_stopped"] != true {
		t.Fatalf("usage.poll_stopped = %v, want true", usage["poll_stopped"])
	}
	if windows := usage["windows"].([]coreauth.UsageWindow); len(windows) == 0 || windows[0].UsedPercent != 59 {
		t.Fatalf("usage.windows = %+v, want live 59%%", windows)
	}

	// 2. Good renewal (new refresh + access tokens) clears sign-in state and resumes full usage polling.
	executor.refreshErr = nil
	renewedMeta := current.Clone()
	renewedMeta.Metadata["refresh_token"] = "fresh-refresh-2"
	if _, err := manager.Update(context.Background(), renewedMeta); err != nil {
		t.Fatalf("update refresh_token before good renewal: %v", err)
	}
	if _, err := manager.ForceRefreshAuth(context.Background(), "codex-auto-pro.json"); err != nil {
		t.Fatalf("ForceRefreshAuth good renewal: %v", err)
	}
	h.refreshUsage(context.Background(), now.Add(time.Minute))
	if pollCalls != 2 {
		t.Fatalf("pollCalls after good renewal = %d, want 2", pollCalls)
	}
	after, _ := manager.GetByID("codex-auto-pro.json")
	afterEntry := h.buildAuthFileEntry(after, authFileQuotaContext{v8: true})
	afterUsage := afterEntry["usage"].(gin.H)
	if afterEntry["requires_sign_in"] != false || afterEntry["renewal_state"] != coreauth.RenewalStateRenewalVerified || afterEntry["refresh_error"] != nil {
		t.Fatalf("good renewal did not clear renewal state: requires_sign_in=%v renewal_state=%v refresh_error=%v", afterEntry["requires_sign_in"], afterEntry["renewal_state"], afterEntry["refresh_error"])
	}
	if afterEntry["next_action"] != nil {
		t.Fatalf("next_action after good renewal = %v, want absent", afterEntry["next_action"])
	}
	if afterUsage["poll_stopped"] != false {
		t.Fatalf("poll_stopped after good renewal = %v, want false", afterUsage["poll_stopped"])
	}
	if fetched, ok := afterUsage["fetched_at"].(time.Time); !ok || !fetched.Equal(now.Add(time.Minute)) {
		t.Fatalf("usage.fetched_at after good renewal = %v, want %v", afterUsage["fetched_at"], now.Add(time.Minute))
	}

	// 3. Expired invalidated refresh token reports expired_sign_in_required and unavailable.
	expired := &coreauth.Auth{
		ID: "codex-expired.json", Provider: "codex", Status: coreauth.StatusActive,
		FileName: "codex-expired.json", Attributes: map[string]string{"path": "codex-expired.json"},
		Metadata: map[string]any{
			"access_token":  "expired-access",
			"refresh_token": "dead-refresh-exp",
			"expired":       now.Add(-time.Hour).Format(time.RFC3339),
		},
	}
	if _, err := manager.Register(context.Background(), expired); err != nil {
		t.Fatalf("register expired: %v", err)
	}
	executor.refreshErr = errors.New(`token refresh failed with status 401: {"error":{"code":"refresh_token_invalidated","message":"Your refresh token has been invalidated. Please try signing in again."}}`)
	if _, err := manager.ForceRefreshAuth(context.Background(), "codex-expired.json"); err == nil {
		t.Fatal("ForceRefreshAuth unexpectedly succeeded for expired invalidated credential")
	}
	expGot, _ := manager.GetByID("codex-expired.json")
	expEntry := h.buildAuthFileEntry(expGot, authFileQuotaContext{v8: true})
	if expEntry["status"] != coreauth.StatusError || expEntry["unavailable"] != true || expEntry["renewal_state"] != coreauth.RenewalStateExpiredSignInRequired || expEntry["next_action"] != "sign_in" {
		t.Fatalf("unexpected expired entry: status=%v unavailable=%v renewal_state=%v next_action=%v", expEntry["status"], expEntry["unavailable"], expEntry["renewal_state"], expEntry["next_action"])
	}

	// 4. Non-auth temporary poll error does not require sign-in or stop polling.
	transient := &coreauth.Auth{
		ID: "codex-503.json", Provider: "codex", Status: coreauth.StatusActive,
		FileName: "codex-503.json", Attributes: map[string]string{"path": "codex-503.json"},
		Metadata: map[string]any{
			"access_token":  "transient-access",
			"refresh_token": "transient-refresh",
			"expired":       expiry.Format(time.RFC3339),
		},
	}
	if _, err := manager.Register(context.Background(), transient); err != nil {
		t.Fatalf("register transient: %v", err)
	}
	h.refreshUsage(context.Background(), now.Add(2*time.Minute))
	trGot, _ := manager.GetByID("codex-503.json")
	trEntry := h.buildAuthFileEntry(trGot, authFileQuotaContext{v8: true})
	trUsage := trEntry["usage"].(gin.H)
	if trEntry["requires_sign_in"] != false || trEntry["renewal_state"] == coreauth.RenewalStateSignInRequired || trEntry["renewal_state"] == coreauth.RenewalStateExpiredSignInRequired {
		t.Fatalf("non-auth 503 wrongly flagged sign-in: requires_sign_in=%v renewal_state=%v", trEntry["requires_sign_in"], trEntry["renewal_state"])
	}
	if trUsage["poll_stopped"] != false || trUsage["error"] == nil {
		t.Fatalf("non-auth 503 usage state wrong: poll_stopped=%v error=%v", trUsage["poll_stopped"], trUsage["error"])
	}
}

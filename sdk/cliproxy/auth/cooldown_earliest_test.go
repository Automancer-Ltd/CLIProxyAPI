package auth

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

func claudeSpentAuth(id string, now time.Time, fiveHourUsed float64, fiveHourReset time.Duration, weeklyUsed float64, weeklyReset time.Duration) *Auth {
	return &Auth{
		ID:       id,
		Provider: "claude",
		Quota: QuotaState{
			ObservedAt: now,
			Signals: map[string]string{
				"Anthropic-Ratelimit-Unified-5h-Utilization": strconv.FormatFloat(fiveHourUsed, 'f', -1, 64),
				"Anthropic-Ratelimit-Unified-5h-Reset":       strconv.FormatInt(now.Add(fiveHourReset).Unix(), 10),
				"Anthropic-Ratelimit-Unified-7d-Utilization": strconv.FormatFloat(weeklyUsed, 'f', -1, 64),
				"Anthropic-Ratelimit-Unified-7d-Reset":       strconv.FormatInt(now.Add(weeklyReset).Unix(), 10),
			},
		},
	}
}

func claudeCoolingAuth(id, model string, now time.Time, cooldown time.Duration) *Auth {
	resetAt := now.Add(cooldown)
	return &Auth{
		ID:          id,
		Provider:    "claude",
		Unavailable: true,
		Quota: QuotaState{
			Exceeded:      true,
			Reason:        "quota",
			NextRecoverAt: resetAt,
			ObservedAt:    now,
			Signals: map[string]string{
				"Anthropic-Ratelimit-Unified-Status":    "rejected",
				"Anthropic-Ratelimit-Unified-5h-Status": "rejected",
				"Anthropic-Ratelimit-Unified-5h-Reset":  strconv.FormatInt(resetAt.Unix(), 10),
				"Anthropic-Ratelimit-Unified-Reset":     strconv.FormatInt(resetAt.Unix(), 10),
			},
		},
		ModelStates: map[string]*ModelState{
			model: {
				Status:         StatusError,
				Unavailable:    true,
				NextRetryAfter: resetAt,
				UpdatedAt:      now,
				Quota: QuotaState{
					Exceeded:      true,
					Reason:        "quota",
					NextRecoverAt: resetAt,
					ObservedAt:    now,
				},
				LastError: &Error{
					Code:       "rate_limit_error",
					Message:    "This request would exceed your account's rate limit. Please try again later.",
					HTTPStatus: http.StatusTooManyRequests,
				},
			},
		},
	}
}

func assertCooldownRetryAfterNear(t *testing.T, err error, want time.Duration, tolerance time.Duration) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected 429 cooldown error (~%v), got nil", want)
	}
	var cooldown *modelCooldownError
	if !errors.As(err, &cooldown) {
		t.Fatalf("expected *modelCooldownError, got %T: %v", err, err)
	}
	if cooldown.StatusCode() != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", cooldown.StatusCode())
	}
	rawRetryAfter := SafeResponseHeaders(err).Get("Retry-After")
	gotSeconds, errParse := strconv.ParseInt(rawRetryAfter, 10, 64)
	if errParse != nil {
		t.Fatalf("Retry-After = %q, parse err = %v", rawRetryAfter, errParse)
	}
	got := time.Duration(gotSeconds) * time.Second
	if diff := got - want; diff < -tolerance || diff > tolerance {
		t.Fatalf("Retry-After = %v (%s), want %v (±%v); error=%s", got, rawRetryAfter, want, tolerance, err.Error())
	}
	bodyResetSeconds := ojson.Get(err.Error(), "error.reset_seconds").Int()
	bodyReset := time.Duration(bodyResetSeconds) * time.Second
	if diff := bodyReset - want; diff < -tolerance || diff > tolerance {
		t.Fatalf("error.reset_seconds = %v, want %v (±%v); error=%s", bodyReset, want, tolerance, err.Error())
	}
}

func registerCooldownTestAuths(t *testing.T, m *Manager, model string, auths []*Auth) {
	t.Helper()
	reg := registry.GetGlobalRegistry()
	for _, a := range auths {
		reg.RegisterClient(a.ID, a.Provider, []*registry.ModelInfo{{ID: model}})
		id := a.ID
		t.Cleanup(func() { reg.UnregisterClient(id) })
		if _, err := m.Register(context.Background(), a); err != nil {
			t.Fatalf("register %s: %v", a.ID, err)
		}
	}
}

// Reproduces the 25 Dec 2026 auto-vps incident (t45231): Liyana was cooling down
// until 16:20 (3h53m) while Simba (3m), Mahnoor (1h13m), Auto Team (2h13m), and
// Laraib (3h03m) were excluded by the paid-credits guard at 100% 5h utilization.
// Unpinned requests must report the earliest reopening among eligible logins
// (Simba, ~3m), excluding pin_only, disabled, dead, held, and 7d-spent logins.
func TestCooldownEarliestIncludesSpentEligibleLogins(t *testing.T) {
	const model = "claude-cooldown-earliest-incident"
	now := time.Now().Truncate(time.Second)

	simba := claudeSpentAuth("simba", now, 1.0, 3*time.Minute, 0.39, 5*24*time.Hour)
	mahnoor := claudeSpentAuth("mahnoor", now, 1.0, 73*time.Minute, 0.34, 5*24*time.Hour)
	autoTeam := claudeSpentAuth("auto-team", now, 1.0, 133*time.Minute, 0.34, 5*24*time.Hour)
	laraib := claudeSpentAuth("laraib", now, 1.0, 183*time.Minute, 0.40, 6*24*time.Hour)
	liyana := claudeCoolingAuth("liyana", model, now, 233*time.Minute)

	// Must be excluded even though they appear to reopen sooner (or are open now).
	pinOnly := claudeSpentAuth("gdp-team", now, 0.18, 10*time.Second, 0.18, 6*24*time.Hour)
	pinOnly.Metadata = map[string]any{MetadataPinOnly: true, MetadataGroup: "gdp-team"}

	disabled := claudeSpentAuth("disabled-soon", now, 1.0, 10*time.Second, 0.10, 5*24*time.Hour)
	disabled.Disabled = true

	dead := claudeSpentAuth("dead-soon", now, 1.0, 10*time.Second, 0.10, 5*24*time.Hour)
	dead.Status = StatusError
	dead.LastError = &Error{Code: "unauthorized", HTTPStatus: http.StatusUnauthorized, Message: "invalid_grant"}

	held := claudeSpentAuth("held-soon", now, 1.0, 10*time.Second, 0.10, 5*24*time.Hour)
	held.Metadata = map[string]any{MetadataHoldUntil: now.Add(24 * time.Hour).UTC().Format(time.RFC3339)}

	// 5h resets in 1m, but 7d is also 100% and resets in 48h: must respect 7d.
	weeklySpent := claudeSpentAuth("weekly-spent", now, 1.0, time.Minute, 1.0, 48*time.Hour)

	m := NewManager(nil, &ConsumeFirstSelector{}, nil)
	m.RegisterExecutor(&authFallbackExecutor{id: "claude"})
	registerCooldownTestAuths(t, m, model, []*Auth{
		simba, mahnoor, autoTeam, laraib, liyana,
		pinOnly, disabled, dead, held, weeklySpent,
	})

	_, err := m.Execute(context.Background(), []string{"claude"}, cliproxyexecutor.Request{Model: model}, cliproxyexecutor.Options{})
	assertCooldownRetryAfterNear(t, err, 3*time.Minute, 5*time.Second)

	// Claude unified headers must reflect the earliest reopening (~3m), not Liyana (~3h53m).
	var cooldown *modelCooldownError
	errors.As(err, &cooldown)
	hdrs := cooldown.Headers()
	if gotClaim := hdrs.Get("Anthropic-Ratelimit-Unified-Representative-Claim"); gotClaim != "five_hour" {
		t.Fatalf("Representative-Claim = %q, want five_hour", gotClaim)
	}
	if rawReset := hdrs.Get("Anthropic-Ratelimit-Unified-Reset"); rawReset != "" {
		resetEpoch, errParse := strconv.ParseInt(rawReset, 10, 64)
		if errParse != nil {
			t.Fatalf("Unified-Reset parse error: %v", errParse)
		}
		got := time.Until(time.Unix(resetEpoch, 0))
		if got < 2*time.Minute || got > 4*time.Minute {
			t.Fatalf("Unified-Reset delta = %v, want ~3m", got)
		}
	}

	// Pinned request to pin_only account must still work.
	resp, errPin := m.Execute(context.Background(), []string{"claude"}, cliproxyexecutor.Request{Model: model}, cliproxyexecutor.Options{
		Metadata: map[string]any{cliproxyexecutor.AccountPinMetadataKey: "gdp-team"},
	})
	if errPin != nil || string(resp.Payload) != pinOnly.ID {
		t.Fatalf("pinned Execute = %q, %v; want %q, nil", string(resp.Payload), errPin, pinOnly.ID)
	}
}

func TestCooldownEarliestAllSpentNoCooldown(t *testing.T) {
	const model = "claude-cooldown-earliest-all-spent"
	now := time.Now().Truncate(time.Second)

	soon := claudeSpentAuth("soon", now, 1.0, 5*time.Minute, 0.2, 5*24*time.Hour)
	late := claudeSpentAuth("late", now, 1.0, 90*time.Minute, 0.2, 5*24*time.Hour)
	weekly := claudeSpentAuth("weekly", now, 1.0, 1*time.Minute, 1.0, 72*time.Hour)
	pinOnly := claudeSpentAuth("pin-only", now, 0.1, 1*time.Second, 0.1, 5*24*time.Hour)
	pinOnly.Metadata = map[string]any{MetadataPinOnly: true}

	m := NewManager(nil, &ConsumeFirstSelector{}, nil)
	m.RegisterExecutor(&authFallbackExecutor{id: "claude"})
	registerCooldownTestAuths(t, m, model, []*Auth{soon, late, weekly, pinOnly})

	_, err := m.Execute(context.Background(), []string{"claude"}, cliproxyexecutor.Request{Model: model}, cliproxyexecutor.Options{})
	assertCooldownRetryAfterNear(t, err, 5*time.Minute, 5*time.Second)
}

func TestCooldownEarliestRespectsStaleCooldownPastWindowReset(t *testing.T) {
	const model = "claude-cooldown-earliest-stale"
	now := time.Now().Truncate(time.Second)

	// Reopens at 3m by 5h window, but also carries a cooldown until 25m.
	spentWithLongerCooldown := claudeCoolingAuth("spent-stale-cd", model, now, 25*time.Minute)
	spentWithLongerCooldown.Quota.Signals["Anthropic-Ratelimit-Unified-5h-Utilization"] = "1"
	spentWithLongerCooldown.Quota.Signals["Anthropic-Ratelimit-Unified-5h-Reset"] = strconv.FormatInt(now.Add(3*time.Minute).Unix(), 10)
	spentWithLongerCooldown.Quota.Signals["Anthropic-Ratelimit-Unified-7d-Utilization"] = "0.2"
	spentWithLongerCooldown.Quota.Signals["Anthropic-Ratelimit-Unified-7d-Reset"] = strconv.FormatInt(now.Add(5*24*time.Hour).Unix(), 10)

	// Reopened window in the past (-1m) but still carries a stale cooldown until 30m.
	reopenedStaleCD := claudeCoolingAuth("reopened-stale-cd", model, now, 30*time.Minute)
	reopenedStaleCD.Quota.Signals["Anthropic-Ratelimit-Unified-5h-Utilization"] = "1"
	reopenedStaleCD.Quota.Signals["Anthropic-Ratelimit-Unified-5h-Reset"] = strconv.FormatInt(now.Add(-1*time.Minute).Unix(), 10)

	// Cleanly reopens at 15m -> earliest true reopening is 15m.
	mahnoor := claudeSpentAuth("mahnoor", now, 1.0, 15*time.Minute, 0.2, 5*24*time.Hour)

	m := NewManager(nil, &ConsumeFirstSelector{}, nil)
	m.RegisterExecutor(&authFallbackExecutor{id: "claude"})
	registerCooldownTestAuths(t, m, model, []*Auth{spentWithLongerCooldown, reopenedStaleCD, mahnoor})

	_, err := m.Execute(context.Background(), []string{"claude"}, cliproxyexecutor.Request{Model: model}, cliproxyexecutor.Options{})
	assertCooldownRetryAfterNear(t, err, 15*time.Minute, 5*time.Second)
}

func TestCooldownEarliestMultipleCoolingLogins(t *testing.T) {
	const model = "claude-cooldown-earliest-multi-cooling"
	now := time.Now().Truncate(time.Second)

	for _, tc := range []struct {
		name     string
		selector Selector
	}{
		{name: "consume-first (legacy path)", selector: &ConsumeFirstSelector{}},
		{name: "fill-first (scheduler path)", selector: &FillFirstSelector{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := claudeCoolingAuth("a-late", model, now, 2*time.Hour)
			b := claudeCoolingAuth("b-soon", model, now, 10*time.Minute)
			c := claudeCoolingAuth("c-mid", model, now, 45*time.Minute)

			m := NewManager(nil, tc.selector, nil)
			m.RegisterExecutor(&authFallbackExecutor{id: "claude"})
			registerCooldownTestAuths(t, m, model, []*Auth{a, b, c})

			_, err := m.Execute(context.Background(), []string{"claude"}, cliproxyexecutor.Request{Model: model}, cliproxyexecutor.Options{})
			assertCooldownRetryAfterNear(t, err, 10*time.Minute, 5*time.Second)
		})
	}
}

func TestCooldownEarliestAnnotatePoolTerminalErrorIncludesSpent(t *testing.T) {
	const model = "claude-cooldown-earliest-annotate"
	now := time.Now().Truncate(time.Second)

	simba := claudeSpentAuth("simba", now, 1.0, 3*time.Minute, 0.39, 5*24*time.Hour)
	liyana := claudeCoolingAuth("liyana", model, now, 233*time.Minute)

	m := NewManager(nil, &ConsumeFirstSelector{}, nil)
	m.RegisterExecutor(&authFallbackExecutor{id: "claude"})
	registerCooldownTestAuths(t, m, model, []*Auth{simba, liyana})

	lastErr := &Error{Code: "rate_limit_error", Message: "rate_limit_error", HTTPStatus: http.StatusTooManyRequests}
	annotated := m.annotatePoolCooldownTerminalErrorWithAttemptedAt(
		context.Background(),
		[]string{"claude"},
		model,
		cliproxyexecutor.Options{},
		lastErr,
		now.Add(233*time.Minute),
		nil,
		now,
	)
	rawRetryAfter := SafeResponseHeaders(annotated).Get("Retry-After")
	gotSeconds, errParse := strconv.ParseInt(rawRetryAfter, 10, 64)
	if errParse != nil {
		t.Fatalf("Retry-After = %q, parse err = %v", rawRetryAfter, errParse)
	}
	got := time.Duration(gotSeconds) * time.Second
	if got < 175*time.Second || got > 185*time.Second {
		t.Fatalf("annotated Retry-After = %v, want ~3m (180s)", got)
	}
}

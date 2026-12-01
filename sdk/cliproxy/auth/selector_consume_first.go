package auth

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

const (
	// consumeFirstSpentPercent stops an account: any window this full with a future
	// reset leaves it no headroom until that window resets (the Tracker's BLOCKED_PCT).
	// A stopped account sorts after every other one but stays usable as a last resort.
	consumeFirstSpentPercent = 98.0
)

// ConsumeFirstSelector chooses the credential by the estate's shared pace law
// (Waseem, 1 Dec 2026, t30845), the same numbers as the Tracker's mainWindow and
// betterReading in apps/tracker/src/hub.ts, so the account the Tracker ranked is the
// one a run uses. Credentials are ranked from the passive quota headers each one last
// returned (Claude anthropic-ratelimit-unified-*, Codex x-codex-primary/secondary-*):
//  1. not stopped before stopped: a window at or above consumeFirstSpentPercent with a
//     future reset stops the account until it resets;
//  2. a known main window before an unknown one. The main window is the longest of
//     known length (the most used among equals); shorter windows only stop;
//  3. under pace before on or over pace. A main window with no future reset (just
//     reset, or unstarted) counts as 0% used with its reset one window length away,
//     so it is never ranked last. Under pace means used is 0, or used is below the
//     share of the window already gone;
//  4. the soonest main reset, then the least used, then credential ID (fill-first).
//
// A credential with no observation (another provider, a fresh restart) has no main
// window, ranks after every credential with one and falls back to ID order.
type ConsumeFirstSelector struct{}

type consumeFirstRank struct {
	spent   bool
	known   bool
	under   bool
	resetAt time.Time
	used    float64 // main window used percent
	peak    float64 // highest live used percent, for display
}

type quotaWindow struct {
	used    float64
	minutes float64
	resetAt time.Time
}

// Pick returns the available credential with the best consume-first rank.
func (s *ConsumeFirstSelector) Pick(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, auths []*Auth) (*Auth, error) {
	_ = opts
	now := time.Now()
	available, err := getSelectorAvailableAuths(ctx, auths, provider, model, now)
	if err != nil {
		return nil, err
	}
	available = preferCodexWebsocketAuths(ctx, provider, available)
	best := available[0]
	bestRank := consumeFirstRankOf(best, now)
	for _, candidate := range available[1:] {
		if rank := consumeFirstRankOf(candidate, now); rank.before(bestRank) {
			best, bestRank = candidate, rank
		}
	}
	return best, nil
}

// ConsumeFirstStanding reports the figures consume-first ranks a credential on: the
// weekly reset it waits for (zero when unknown), its highest live used percent, and
// whether it is spent. Management views use it to show the router's own order.
func ConsumeFirstStanding(auth *Auth, now time.Time) (resetAt time.Time, usedPercent float64, spent bool) {
	if auth == nil {
		return time.Time{}, 0, false
	}
	rank := consumeFirstRankOf(auth, now)
	return rank.resetAt, rank.peak, rank.spent
}

func (r consumeFirstRank) before(other consumeFirstRank) bool {
	if r.spent != other.spent {
		return !r.spent
	}
	if r.known != other.known {
		return r.known
	}
	if !r.known {
		return false
	}
	if r.under != other.under {
		return r.under
	}
	if !r.resetAt.Equal(other.resetAt) {
		return r.resetAt.Before(other.resetAt)
	}
	return r.used < other.used
}

func consumeFirstRankOf(auth *Auth, now time.Time) consumeFirstRank {
	var rank consumeFirstRank
	var mainUsed, mainLength float64
	var mainReset time.Time
	for _, window := range quotaWindowsFromSignalsAll(auth.Quota.Signals, auth.Quota.ObservedAt, true) {
		used, resetAt := window.used, window.resetAt
		live := resetAt.After(now)
		if live {
			if used >= consumeFirstSpentPercent {
				rank.spent = true
			}
			if used > rank.peak {
				rank.peak = used
			}
		} else if window.minutes > 0 {
			// Just reset or unstarted: fully unused, its reset one window length away.
			used = 0
			resetAt = now.Add(time.Duration(window.minutes) * time.Minute)
		}
		if window.minutes <= 0 {
			continue
		}
		if window.minutes > mainLength || (window.minutes == mainLength && used > mainUsed) {
			mainUsed, mainLength, mainReset = used, window.minutes, resetAt
		}
	}
	if mainLength == 0 {
		return rank
	}
	length := time.Duration(mainLength) * time.Minute
	gone := math.Min(1, math.Max(0, 1-float64(mainReset.Sub(now))/float64(length)))
	rank.known = true
	rank.resetAt = mainReset
	rank.used = mainUsed
	rank.under = mainUsed < 100 && (mainUsed == 0 || mainUsed < gone*100)
	return rank
}

// quotaWindowsFromSignals reads the Claude, Codex and Devin usage windows from a quota
// observation snapshot. Used figures are percentages (0-100).
func quotaWindowsFromSignals(signals map[string]string, observedAt time.Time) []quotaWindow {
	return quotaWindowsFromSignalsAll(signals, observedAt, false)
}

// quotaWindowsFromSignalsAll is quotaWindowsFromSignals; keepUnreset also returns a window
// the provider reported with no reset time (unstarted), which the pace law counts as unused.
func quotaWindowsFromSignalsAll(signals map[string]string, observedAt time.Time, keepUnreset bool) []quotaWindow {
	if len(signals) == 0 {
		return nil
	}
	get := func(name string) (float64, bool) {
		value, errParse := strconv.ParseFloat(strings.TrimSpace(signals[http.CanonicalHeaderKey(name)]), 64)
		return value, errParse == nil
	}
	var windows []quotaWindow
	add := func(window quotaWindow) {
		if keepUnreset || !window.resetAt.IsZero() {
			windows = append(windows, window)
		}
	}
	// Claude reports utilization as a 0-1 fraction and resets as Unix seconds.
	for _, claude := range []struct {
		key     string
		minutes float64
	}{{"5h", 300}, {"7d", 7 * 24 * 60}} {
		prefix := "anthropic-ratelimit-unified-" + claude.key + "-"
		utilization, hasUtilization := get(prefix + "utilization")
		reset, hasReset := get(prefix + "reset")
		if !hasUtilization && !hasReset {
			continue
		}
		add(quotaWindow{used: utilization * 100, minutes: claude.minutes, resetAt: unixTime(reset)})
	}
	// Codex reports used percent, window length, and either an absolute reset
	// (Unix seconds) or a reset relative to the observation.
	for _, codex := range []struct {
		prefix  string
		minutes float64
	}{{"x-codex-primary-", 300}, {"x-codex-secondary-", 7 * 24 * 60}} {
		used, hasUsed := get(codex.prefix + "used-percent")
		minutes, hasMinutes := get(codex.prefix + "window-minutes")
		if !hasUsed && !hasMinutes {
			continue
		}
		if !hasMinutes {
			minutes = codex.minutes
		}
		var resetAt time.Time
		if reset, ok := get(codex.prefix + "reset-at"); ok {
			resetAt = unixTime(reset)
		} else if after, okAfter := get(codex.prefix + "reset-after-seconds"); okAfter && !observedAt.IsZero() {
			resetAt = observedAt.Add(time.Duration(after * float64(time.Second)))
		}
		add(quotaWindow{used: used, minutes: minutes, resetAt: resetAt})
	}
	// Devin records remaining percent and RFC3339 resets under its own keys.
	for _, devin := range []struct {
		key     string
		minutes float64
	}{{"daily", 24 * 60}, {"weekly", 7 * 24 * 60}} {
		if remaining, ok := devinRemainingPercent(signals[devin.key+"_quota_remaining_percent"]); ok {
			resetAt, _ := time.Parse(time.RFC3339, signals[devin.key+"_quota_reset_at"])
			add(quotaWindow{used: float64(100 - remaining), minutes: devin.minutes, resetAt: resetAt})
		}
	}
	return windows
}

func unixTime(seconds float64) time.Time {
	if seconds <= 0 {
		return time.Time{}
	}
	return time.Unix(int64(seconds), 0)
}

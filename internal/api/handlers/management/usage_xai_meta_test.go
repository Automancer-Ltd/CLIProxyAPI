package management

import (
	"testing"
	"time"

	gjson "github.com/MoeForge/moego/ojson"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// Grok Ultra's billing leaves out a zero usage figure (t30857): the weekly period is
// still a window, and it is unused.
func TestParseXAIUsageReadsAnOmittedZeroAsAnUnusedWeek(t *testing.T) {
	body := gjson.Parse(`{"config":{"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY","start":"2026-12-01T13:57:28.255+00:00","end":"2026-12-08T13:57:28.255+00:00"},"prepaidBalance":{"val":0}}}`)
	result := parseXAIUsage(body)
	if len(result.windows) != 1 {
		t.Fatalf("windows = %d, want 1", len(result.windows))
	}
	if window := result.windows[0]; window.UsedPercent != 0 || window.WindowMinutes != usageWeekMinutes || window.ResetAt.IsZero() {
		t.Fatalf("window = %+v, want 0%% of a 7d window with a reset", window)
	}
	if got := parseXAIUsage(gjson.Parse(`{"config":{}}`)); len(got.windows) != 0 {
		t.Fatalf("a body with no period gave %d windows, want none", len(got.windows))
	}
}

func TestUsageLiveWindowsKeepsOnlyWindowsNotYetReset(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	got := usageLiveWindows([]coreauth.UsageWindow{
		{UsedPercent: 28, WindowMinutes: usageWeekMinutes, ResetAt: now.Add(48 * time.Hour)},
		{UsedPercent: 5, WindowMinutes: 300, ResetAt: now.Add(-time.Hour)},
	}, now)
	if len(got) != 1 || got[0].UsedPercent != 28 {
		t.Fatalf("live windows = %+v, want only the weekly one", got)
	}
}

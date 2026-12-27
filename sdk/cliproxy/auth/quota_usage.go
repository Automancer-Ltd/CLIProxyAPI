package auth

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// UsageWindow is one allowance window as a management view shows it.
type UsageWindow struct {
	// Label names a window that is not the account's main 5-hour or weekly one,
	// for example a model-scoped weekly limit. Empty for the main windows.
	Label         string    `json:"label,omitempty"`
	UsedPercent   float64   `json:"used_percent"`
	WindowMinutes float64   `json:"window_minutes,omitempty"`
	ResetAt       time.Time `json:"reset_at,omitzero"`
}

// QuotaUsageWindows returns the windows read from a quota observation snapshot:
// Claude and Codex (the figures consume-first ranks on) and Devin's daily and
// weekly quota, which its executor records as remaining percentages.
func QuotaUsageWindows(quota QuotaState) []UsageWindow {
	windows := quotaWindowsFromSignals(quota.Signals, quota.ObservedAt)
	out := make([]UsageWindow, 0, len(windows))
	for _, window := range windows {
		out = append(out, UsageWindow{UsedPercent: window.used, WindowMinutes: window.minutes, ResetAt: window.resetAt})
	}
	return out
}

// ObserveQuotaSignals records quota signals a usage poll read in the credential's own
// signal format (Devin's), replacing the older snapshot whole, so the router ranks and
// guards the account on them as it does on Claude and Codex headers.
func (m *Manager) ObserveQuotaSignals(id string, signals map[string]string, observedAt time.Time) bool {
	if len(signals) == 0 {
		return false
	}
	return m.observeQuota(id, observedAt, func(auth *Auth) bool {
		auth.Quota.Signals, auth.Quota.ObservedAt = signals, observedAt
		return true
	})
}

// ObserveQuota records quota headers obtained out of band (a provider usage
// endpoint, or a snapshot persisted before a restart) as if the credential had
// returned them on a response. A snapshot older than the current one is
// ignored, so a poll never overwrites fresher headers from live traffic.
func (m *Manager) ObserveQuota(id string, headers http.Header, observedAt time.Time) bool {
	return m.observeQuota(id, observedAt, func(auth *Auth) bool {
		return auth.Quota.ObserveResponseHeadersForProvider(auth.Provider, headers, observedAt)
	})
}

// ReleaseCredentialQuotaAfterUsageRead clears only an account-wide quota
// cooldown when a newer complete provider usage read shows that every window
// is open and the prior blocking reset has moved later. Independent model and
// authentication cooldowns are restored by ReleaseCredentialQuota.
func (m *Manager) ReleaseCredentialQuotaAfterUsageRead(id string, cooldownObservedAt, fetchedAt time.Time, windows []UsageWindow) bool {
	if m == nil || strings.TrimSpace(id) == "" || cooldownObservedAt.IsZero() || fetchedAt.IsZero() || !fetchedAt.After(cooldownObservedAt) || len(windows) == 0 {
		return false
	}
	now := fetchedAt
	releaseMutation := m.lockAuthMutation(id)
	defer releaseMutation()
	m.mu.Lock()
	auth := m.auths[id]
	if auth == nil || (strings.ToLower(strings.TrimSpace(auth.Provider)) != "codex" && strings.ToLower(strings.TrimSpace(auth.Provider)) != "claude") ||
		!auth.Quota.Exceeded || auth.Quota.Reason != "credential_quota" || !auth.Quota.NextRecoverAt.After(now) ||
		!auth.Quota.ObservedAt.Equal(cooldownObservedAt) {
		m.mu.Unlock()
		return false
	}
	blockedReset := auth.Quota.NextRecoverAt
	laterReset := false
	for _, window := range windows {
		if window.ResetAt.IsZero() || window.UsedPercent < 0 || window.UsedPercent >= 100 {
			m.mu.Unlock()
			return false
		}
		if window.ResetAt.After(blockedReset) {
			laterReset = true
		}
	}
	if !laterReset || !ReleaseCredentialQuota(auth, now) {
		m.mu.Unlock()
		return false
	}
	auth.Generation++
	auth.UpdatedAt = now
	snapshot := auth.Clone()
	errPersist := m.persistLocked(context.Background(), auth)
	m.mu.Unlock()
	if errPersist != nil {
		return false
	}
	if m.scheduler != nil {
		m.scheduler.upsertAuth(snapshot)
	}
	if !m.applyAuthRegistryProjections(snapshot, now) {
		m.scheduleAuthRegistryProjectionResync(snapshot)
	}
	m.persistCooldownStates(context.Background())
	return true
}

// observeQuota applies a newer quota observation and publishes the credential to the
// scheduler, whose cloned snapshot decides eligibility (spent, paid-credits guard).
func (m *Manager) observeQuota(id string, observedAt time.Time, apply func(*Auth) bool) bool {
	if m == nil || observedAt.IsZero() {
		return false
	}
	m.mu.Lock()
	auth, ok := m.auths[id]
	if !ok || auth == nil || !observedAt.After(auth.Quota.ObservedAt) || !apply(auth) {
		m.mu.Unlock()
		return false
	}
	snapshot := auth.Clone()
	m.mu.Unlock()
	if m.scheduler != nil {
		m.scheduler.upsertAuth(snapshot)
	}
	return true
}

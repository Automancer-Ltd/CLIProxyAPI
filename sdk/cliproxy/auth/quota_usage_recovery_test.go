package auth

import (
	"context"
	"testing"
	"time"
)

func TestReleaseCredentialQuotaAfterUsageRead(t *testing.T) {
	tests := []struct {
		name      string
		provider  string
		fetchedAt time.Time
		windows   []UsageWindow
		wantClear bool
	}{
		{
			name:      "early reset releases account quota",
			provider:  "codex",
			fetchedAt: time.Unix(200, 0),
			windows:   []UsageWindow{{UsedPercent: 0, ResetAt: time.Unix(300, 0)}, {UsedPercent: 12, ResetAt: time.Unix(400, 0)}},
			wantClear: true,
		},
		{
			name:      "stale read keeps quota",
			provider:  "codex",
			fetchedAt: time.Unix(99, 0),
			windows:   []UsageWindow{{UsedPercent: 0, ResetAt: time.Unix(300, 0)}},
		},
		{
			name:      "full window keeps quota",
			provider:  "claude",
			fetchedAt: time.Unix(200, 0),
			windows:   []UsageWindow{{UsedPercent: 100, ResetAt: time.Unix(400, 0)}},
		},
		{
			name:      "auth failure is not a credential quota",
			provider:  "claude",
			fetchedAt: time.Unix(200, 0),
			windows:   []UsageWindow{{UsedPercent: 0, ResetAt: time.Unix(400, 0)}},
			wantClear: false,
		},
		{
			name:      "missing window keeps quota",
			provider:  "codex",
			fetchedAt: time.Unix(200, 0),
			windows:   nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager := NewManager(nil, nil, nil)
			if _, err := manager.Register(context.Background(), &Auth{ID: "credential", Provider: tt.provider}); err != nil {
				t.Fatal(err)
			}
			observedAt := time.Unix(100, 0)
			manager.mu.Lock()
			auth := manager.auths["credential"]
			auth.Quota = QuotaState{Exceeded: true, Reason: "credential_quota", NextRecoverAt: time.Unix(250, 0), ObservedAt: observedAt}
			auth.ModelStates = map[string]*ModelState{"model": {Quota: QuotaState{Exceeded: true, Reason: "quota", NextRecoverAt: time.Unix(500, 0)}}}
			if tt.name == "auth failure is not a credential quota" {
				auth.Quota.Reason = "auth"
			}
			manager.mu.Unlock()

			got := manager.ReleaseCredentialQuotaAfterUsageRead("credential", observedAt, tt.fetchedAt, tt.windows)
			if got != tt.wantClear {
				t.Fatalf("released = %v, want %v", got, tt.wantClear)
			}
			current, _ := manager.GetByID("credential")
			if tt.wantClear && current.Quota.Reason == "credential_quota" {
				t.Fatalf("credential quota reason = %q, want cleared", current.Quota.Reason)
			}
			if !tt.wantClear && current.Quota.Reason == "" {
				t.Fatalf("credential quota state was cleared: %+v", current.Quota)
			}
			if current.ModelStates["model"].Quota.Reason != "quota" {
				t.Fatalf("independent model quota changed: %+v", current.ModelStates["model"].Quota)
			}
		})
	}
}

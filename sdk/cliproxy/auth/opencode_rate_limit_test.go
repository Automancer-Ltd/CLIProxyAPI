package auth

import (
	"context"
	"net/http"
	"testing"
	"time"
)

// The OpenCode Go concurrency 429 recorded by the m6 hub on 24 Nov 2026. The
// executor classifies it as a transient rate limit; MarkResult must then cool
// only the reporting model for the short retry, never as quota.
const opencodeGoConcurrencyLimitBody = `{"error":{"type":"rate_limit_error","message":"Your workspace has reached the concurrency limit for this model (current limit: 20). We may adjust this limit during peak hours to keep access fair across workspaces. Please send fewer requests in parallel and retry when a slot is available."}}`

func TestOpenCodeGoConcurrencyLimitIsShortRetryNotQuota(t *testing.T) {
	withQuotaCooldownEnabled(t)

	retryAfter := 5 * time.Second
	manager := NewManager(nil, nil, nil)
	paid := &Auth{ID: "openai-compatibility:opencode-go:paid", Provider: "openai-compatible-opencode-go"}
	free := &Auth{ID: "openai-compatibility:opencode-zen-free:free", Provider: "openai-compatible-opencode-zen-free"}
	for _, auth := range []*Auth{paid, free} {
		if _, errRegister := manager.Register(context.Background(), auth); errRegister != nil {
			t.Fatalf("register %s: %v", auth.ID, errRegister)
		}
	}

	before := time.Now()
	manager.MarkResult(context.Background(), Result{
		AuthID:     paid.ID,
		Provider:   paid.Provider,
		Model:      "deepseek-v4.1-flash",
		Success:    false,
		RetryAfter: &retryAfter,
		Error: &Error{
			Code:       ErrorCodeTransientRateLimit,
			Message:    opencodeGoConcurrencyLimitBody,
			HTTPStatus: http.StatusTooManyRequests,
		},
	})

	gotPaid, ok := manager.GetByID(paid.ID)
	if !ok || gotPaid == nil {
		t.Fatal("paid entry missing")
	}
	state := gotPaid.ModelStates["deepseek-v4.1-flash"]
	if state == nil {
		t.Fatal("expected model state for the reporting model")
	}
	if !state.Unavailable {
		t.Fatal("reporting model must be unavailable during the short retry")
	}
	if state.NextRetryAfter.Before(before.Add(4*time.Second)) || state.NextRetryAfter.After(before.Add(15*time.Second)) {
		t.Fatalf("NextRetryAfter = %v, want the short retry near 5s", state.NextRetryAfter)
	}
	if state.Quota.Exceeded || state.Quota.Reason == "quota" || state.Quota.BackoffLevel != 0 {
		t.Fatalf("concurrency limit must not be stored as quota, got %+v", state.Quota)
	}
	if gotPaid.Quota.Exceeded || gotPaid.Quota.Reason == "quota" || gotPaid.Quota.Reason == "credential_quota" {
		t.Fatalf("paid credential must not be labelled quota, got %+v", gotPaid.Quota)
	}

	gotFree, _ := manager.GetByID(free.ID)
	if gotFree.Quota.Exceeded || gotFree.Unavailable {
		t.Fatalf("the paid entry's concurrency limit cooled the free entry: %+v", gotFree.Quota)
	}
}

func TestOpenCodeZenFreeUsageLimitDoesNotCoolPaidEntry(t *testing.T) {
	withQuotaCooldownEnabled(t)

	manager := NewManager(nil, nil, nil)
	paid := &Auth{ID: "openai-compatibility:opencode-go:paid", Provider: "openai-compatible-opencode-go"}
	free := &Auth{ID: "openai-compatibility:opencode-zen-free:free", Provider: "openai-compatible-opencode-zen-free"}
	for _, auth := range []*Auth{paid, free} {
		if _, errRegister := manager.Register(context.Background(), auth); errRegister != nil {
			t.Fatalf("register %s: %v", auth.ID, errRegister)
		}
	}

	// The free entry's FreeUsageLimitError keeps today's quota handling, and
	// the cooldown lands on that entry alone even though both share a key.
	manager.MarkResult(context.Background(), Result{
		AuthID:   free.ID,
		Provider: free.Provider,
		Model:    "deepseek-v4.1-flash",
		Success:  false,
		Error: &Error{
			Message:    `{"type":"error","error":{"type":"FreeUsageLimitError","message":"Free usage limit reached."}}`,
			HTTPStatus: http.StatusTooManyRequests,
		},
	})

	gotPaid, _ := manager.GetByID(paid.ID)
	if gotPaid.Quota.Exceeded || gotPaid.Quota.Reason == "quota" || gotPaid.Quota.Reason == "credential_quota" || gotPaid.Unavailable {
		t.Fatalf("free-lane usage limit cooled the paid opencode-go entry: unavailable=%v quota=%+v", gotPaid.Unavailable, gotPaid.Quota)
	}
	for model, state := range gotPaid.ModelStates {
		if state != nil && (state.Unavailable || state.Quota.Exceeded) {
			t.Fatalf("paid model %s cooled by the free entry: %+v", model, state)
		}
	}

	gotFree, _ := manager.GetByID(free.ID)
	state := gotFree.ModelStates["deepseek-v4.1-flash"]
	if state == nil || !state.Quota.Exceeded || state.Quota.Reason != "quota" {
		t.Fatalf("free entry must take the quota cooldown, got %+v", state)
	}
	// A usage-limit 429 with no reset hint takes the quota backoff ladder,
	// whose first step is the one-second base, not the short transient retry.
	if !state.Quota.Exceeded || state.Quota.BackoffLevel != 1 {
		t.Fatalf("usage limit must advance the quota backoff, got %+v", state.Quota)
	}
}

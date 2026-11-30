package executor

import (
	"net/http"
	"testing"
	"time"
)

// The OpenCode Go concurrency 429 the hub recorded on 24 Nov 2026: a
// rate_limit_error naming a concurrency limit and no reset time. It must be a
// short retry, never a quota cooldown.
const openCodeGoConcurrencyLimitBody = `{"error":{"type":"rate_limit_error","message":"Your workspace has reached the concurrency limit for this model (current limit: 20). We may adjust this limit during peak hours to keep access fair across workspaces. Please send fewer requests in parallel and retry when a slot is available."}}`

// The free lane's refusal, returned by the opencode-zen-free entry that shares
// the paid key. It is a spent allowance, so it stays a quota cooldown, and it
// must stay on the entry that reported it.
const openCodeZenFreeUsageLimitBody = `{"type":"error","error":{"type":"FreeUsageLimitError","message":"Free usage limit reached. Free models work in OpenCode (https://opencode.ai); subscribe to OpenCode Go to keep going: https://opencode.ai/go"}}`

func TestOpenCodeGoConcurrencyLimit429IsTransientNotQuota(t *testing.T) {
	now := time.Date(2026, time.November, 24, 12, 15, 26, 0, time.UTC)
	err := openAICompatStatusErrorAt(http.StatusTooManyRequests, nil, []byte(openCodeGoConcurrencyLimitBody), now)

	if !err.IsTransientRateLimit() {
		t.Fatal("concurrency limit 429 must be a transient rate limit, not quota")
	}
	if err.IsCredentialScoped() {
		t.Fatal("concurrency limit must not be credential scoped")
	}
	if err.StatusCode() != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", err.StatusCode())
	}
	if err.RetryAfter() == nil || *err.RetryAfter() != openAICompatTransientRateLimitRetryAfter {
		t.Fatalf("retry after = %v, want the short default %v", err.RetryAfter(), openAICompatTransientRateLimitRetryAfter)
	}
	// The conductor reads the classification through the shared executor
	// contract; the message must still carry the upstream body so a usage
	// limit stays distinguishable from this one.
	if err.Error() != openCodeGoConcurrencyLimitBody {
		t.Fatal("the upstream body must survive on the error")
	}
}

func TestOpenCodeGoConcurrencyLimitHonoursRetryAfter(t *testing.T) {
	now := time.Date(2026, time.November, 24, 12, 15, 26, 0, time.UTC)
	headers := http.Header{"Retry-After": {"8"}}
	err := openAICompatStatusErrorAt(http.StatusTooManyRequests, headers, []byte(openCodeGoConcurrencyLimitBody), now)

	if !err.IsTransientRateLimit() {
		t.Fatal("a concurrency limit stays transient when Retry-After is sent")
	}
	if err.RetryAfter() == nil || *err.RetryAfter() != 8*time.Second {
		t.Fatalf("retry after = %v, want the 8s Retry-After", err.RetryAfter())
	}
}

func TestOpenAICompatRateLimitErrorWithoutUsageLimitIsTransient(t *testing.T) {
	// Any rate_limit_error that names no quota or usage limit is the same
	// short retry, whatever wording the upstream picks.
	body := `{"error":{"type":"rate_limit_error","message":"Too many requests right now, please retry."}}`
	err := openAICompatStatusErrorAt(http.StatusTooManyRequests, nil, []byte(body), time.Now())
	if !err.IsTransientRateLimit() {
		t.Fatal("rate_limit_error without a usage-limit message must be transient")
	}
}

func TestOpenAICompatUsageLimit429StaysQuota(t *testing.T) {
	now := time.Date(2026, time.November, 24, 12, 15, 26, 0, time.UTC)
	cases := []string{
		`{"error":{"type":"usage_limit_reached","message":"You've hit your usage limit.","resets_in_seconds":18000}}`,
		`{"error":{"type":"rate_limit_error","message":"You exceeded your current quota, please check your plan and billing details."}}`,
		`{"error":{"code":"insufficient_quota","message":"You have run out of credits."}}`,
		openCodeZenFreeUsageLimitBody,
	}
	for _, body := range cases {
		err := openAICompatStatusErrorAt(http.StatusTooManyRequests, nil, []byte(body), now)
		if err.IsTransientRateLimit() {
			t.Errorf("usage-limit 429 must keep today's quota handling, got transient for %s", body)
		}
		if err.RetryAfter() != nil {
			t.Errorf("usage-limit body must not gain the short retry hint, got %v for %s", *err.RetryAfter(), body)
		}
	}
}

func TestOpenCodeZenFreeUsageLimitStaysQuota(t *testing.T) {
	// The free lane shares the paid key but is its own credential. Its
	// FreeUsageLimitError must stay a quota failure, so the conductor's quota
	// path records it on the reporting entry and nowhere else.
	err := openAICompatStatusErrorAt(http.StatusTooManyRequests, nil, []byte(openCodeZenFreeUsageLimitBody), time.Now())
	if err.IsTransientRateLimit() {
		t.Fatal("FreeUsageLimitError is a spent allowance and must stay a quota failure")
	}
	if err.IsCredentialScoped() {
		t.Fatal("a free-lane usage limit must not be credential scoped, or it would cool every entry sharing the key")
	}
}

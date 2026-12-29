package auth

import (
	"context"
	"net/http"
	"testing"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

func TestCodexStructuredModelNotFound_ClassificationAndCooldown(t *testing.T) {
	previous := quotaCooldownDisabled.Load()
	quotaCooldownDisabled.Store(false)
	t.Cleanup(func() { quotaCooldownDisabled.Store(previous) })

	testCases := []struct {
		name   string
		status int
		body   string
	}{
		{
			name:   "status 400 with invalid_request_error and model_not_found code",
			status: http.StatusBadRequest,
			body:   `{"error":{"type":"invalid_request_error","code":"model_not_found","message":"The model gpt-5.5 does not exist or you do not have access to it."}}`,
		},
		{
			name:   "status 404 with invalid_request_error and model_not_found code",
			status: http.StatusNotFound,
			body:   `{"error":{"type":"invalid_request_error","code":"model_not_found","message":"The model gpt-5.5 does not exist or you do not have access to it."}}`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			rawErr := &statusBearingError{
				status: tc.status,
				msg:    tc.body,
			}

			if isRequestInvalidError(rawErr) {
				t.Fatalf("isRequestInvalidError(%v) = true, want false (model_not_found is not a caller request fault)", rawErr)
			}

			resultErr := resultErrorFromError(rawErr)
			if resultErr == nil {
				t.Fatal("resultErrorFromError returned nil")
			}
			if resultErr.Code != "model_not_found" {
				t.Fatalf("resultErr.Code = %q, want %q", resultErr.Code, "model_not_found")
			}
			if resultErr.IsRequestScoped() {
				t.Fatal("resultErr must not be marked request-scoped")
			}
			if shouldSkipCredentialCooldown(resultErr) {
				t.Fatalf("shouldSkipCredentialCooldown(%#v) = true, want false", resultErr)
			}

			m := NewManager(nil, nil, nil)
			auth := &Auth{ID: "auth-codex-1", Provider: "codex"}
			if _, errRegister := m.Register(context.Background(), auth); errRegister != nil {
				t.Fatalf("register auth: %v", errRegister)
			}

			model := "gpt-5.5"
			m.MarkResult(context.Background(), Result{
				AuthID:   auth.ID,
				Provider: auth.Provider,
				Model:    model,
				Success:  false,
				Error:    resultErr,
			})

			updated, ok := m.GetByID(auth.ID)
			if !ok || updated == nil {
				t.Fatal("expected auth to be registered")
			}
			state := updated.ModelStates[model]
			if state == nil || !state.Unavailable {
				t.Fatalf("expected model state to be unavailable, got %#v", state)
			}
			if state.LastError == nil || state.LastError.Code != "model_not_found" {
				t.Fatalf("state.LastError = %#v, want code model_not_found", state.LastError)
			}
			remaining := time.Until(state.NextRetryAfter)
			if remaining < 11*time.Hour || remaining > 13*time.Hour {
				t.Fatalf("expected ~12h cooldown, got remaining=%v", remaining)
			}
		})
	}
}

func TestCodexStructuredModelNotFound_SessionAffinityReleased(t *testing.T) {
	previous := quotaCooldownDisabled.Load()
	quotaCooldownDisabled.Store(false)
	t.Cleanup(func() { quotaCooldownDisabled.Store(previous) })

	selector := NewSessionAffinitySelector(&RoundRobinSelector{})
	defer selector.Stop()

	auth1 := &Auth{ID: "auth-1", Provider: "codex"}
	auth2 := &Auth{ID: "auth-2", Provider: "codex"}
	candidates := []*Auth{auth1, auth2}

	opts := cliproxyexecutor.Options{
		Headers: http.Header{
			"X-Session-Id": []string{"session-model-not-found-test"},
		},
	}

	// 1. Initial pick binds to auth-1
	picked, errPick := selector.Pick(context.Background(), "codex", "gpt-5.5", opts, candidates)
	if errPick != nil || picked == nil {
		t.Fatalf("initial Pick failed: %v", errPick)
	}
	if picked.ID != "auth-1" {
		t.Fatalf("initial Pick = %s, want auth-1", picked.ID)
	}

	selector.OnResult(Result{
		AuthID:   picked.ID,
		Provider: "codex",
		Model:    "gpt-5.5",
		Success:  true,
		Options:  opts,
	})

	// 2. Structured model_not_found failure occurs
	rawErr := &statusBearingError{
		status: http.StatusBadRequest,
		msg:    `{"error":{"type":"invalid_request_error","code":"model_not_found","message":"The model gpt-5.5 does not exist or you do not have access to it."}}`,
	}
	resultErr := resultErrorFromError(rawErr)

	selector.OnResult(Result{
		AuthID:   picked.ID,
		Provider: "codex",
		Model:    "gpt-5.5",
		Success:  false,
		Error:    resultErr,
		Options:  opts,
	})

	// 3. Next pick with reverse candidate order must NOT return auth-1 because affinity was released
	reverseCandidates := []*Auth{auth2, auth1}
	nextPicked, errNextPick := selector.Pick(context.Background(), "codex", "gpt-5.5", opts, reverseCandidates)
	if errNextPick != nil || nextPicked == nil {
		t.Fatalf("next Pick failed: %v", errNextPick)
	}
	if nextPicked.ID != "auth-2" {
		t.Fatalf("affinity was not released: got %s, want auth-2", nextPicked.ID)
	}
}

func TestCodexModelNotFound_CallerInputErrorNotModelCooldown(t *testing.T) {
	rawErr := &statusBearingError{
		status: http.StatusBadRequest,
		msg:    `{"error":{"type":"invalid_request_error","message":"The model not found in request body"}}`,
	}
	if !isRequestInvalidError(rawErr) {
		t.Fatalf("isRequestInvalidError(%v) = false, want true for caller request fault", rawErr)
	}
	resultErr := resultErrorFromError(rawErr)
	if resultErr == nil || resultErr.Code != requestScopedErrorCode {
		t.Fatalf("resultErr = %#v, want request_scoped code", resultErr)
	}
	if !shouldSkipCredentialCooldown(resultErr) {
		t.Fatalf("shouldSkipCredentialCooldown(%#v) = false, want true for request fault", resultErr)
	}
}

func TestCodexModelNotFound_Generic404NotModelNotFound(t *testing.T) {
	previous := quotaCooldownDisabled.Load()
	quotaCooldownDisabled.Store(false)
	t.Cleanup(func() { quotaCooldownDisabled.Store(previous) })

	rawErr := &statusBearingError{
		status: http.StatusNotFound,
		msg:    `{"error":{"message":"Not Found"}}`,
	}
	resultErr := resultErrorFromError(rawErr)
	if resultErr != nil && resultErr.Code == "model_not_found" {
		t.Fatalf("resultErr.Code = %q, want generic non-model_not_found code", resultErr.Code)
	}

	m := NewManager(nil, nil, nil)
	auth := &Auth{ID: "auth-codex-generic-404", Provider: "codex"}
	if _, errRegister := m.Register(context.Background(), auth); errRegister != nil {
		t.Fatalf("register auth: %v", errRegister)
	}

	model := "gpt-5.5"
	m.MarkResult(context.Background(), Result{
		AuthID:   auth.ID,
		Provider: auth.Provider,
		Model:    model,
		Success:  false,
		Error:    resultErr,
	})

	updated, ok := m.GetByID(auth.ID)
	if !ok || updated == nil {
		t.Fatal("expected auth to be registered")
	}
	state := updated.ModelStates[model]
	if state != nil && state.LastError != nil && state.LastError.Code == "model_not_found" {
		t.Fatalf("generic 404 should not have model_not_found error code, got %v", state.LastError.Code)
	}
}

func TestCodexTerminalEvent_EndToEndCooldownAndAffinity(t *testing.T) {
	previous := quotaCooldownDisabled.Load()
	quotaCooldownDisabled.Store(false)
	t.Cleanup(func() { quotaCooldownDisabled.Store(previous) })

	selector := NewSessionAffinitySelector(&RoundRobinSelector{})
	defer selector.Stop()

	auth1 := &Auth{ID: "auth-e2e-1", Provider: "codex"}
	auth2 := &Auth{ID: "auth-e2e-2", Provider: "codex"}
	candidates := []*Auth{auth1, auth2}

	opts := cliproxyexecutor.Options{
		Headers: http.Header{"X-Session-Id": []string{"session-e2e-codex-model-not-found"}},
	}

	picked, errPick := selector.Pick(context.Background(), "codex", "gpt-5.5", opts, candidates)
	if errPick != nil || picked == nil || picked.ID != "auth-e2e-1" {
		t.Fatalf("initial pick failed: %v", errPick)
	}

	selector.OnResult(Result{
		AuthID:   picked.ID,
		Provider: "codex",
		Model:    "gpt-5.5",
		Success:  true,
		Options:  opts,
	})

	m := NewManager(nil, nil, nil)
	if _, errReg := m.Register(context.Background(), auth1); errReg != nil {
		t.Fatalf("register auth1: %v", errReg)
	}
	if _, errReg := m.Register(context.Background(), auth2); errReg != nil {
		t.Fatalf("register auth2: %v", errReg)
	}

	rawErr := &statusBearingError{
		status: http.StatusNotFound,
		msg:    `{"error":{"type":"invalid_request_error","code":"model_not_found","message":"The model gpt-5.5 does not exist or you do not have access to it."}}`,
	}
	resultErr := resultErrorFromError(rawErr)
	if resultErr == nil || resultErr.Code != "model_not_found" {
		t.Fatalf("expected preserved model_not_found code, got %#v", resultErr)
	}

	res := Result{
		AuthID:   auth1.ID,
		Provider: auth1.Provider,
		Model:    "gpt-5.5",
		Success:  false,
		Error:    resultErr,
		Options:  opts,
	}

	selector.OnResult(res)
	m.MarkResult(context.Background(), res)

	updated, ok := m.GetByID(auth1.ID)
	if !ok || updated == nil {
		t.Fatal("auth1 missing")
	}
	state := updated.ModelStates["gpt-5.5"]
	if state == nil || !state.Unavailable {
		t.Fatalf("expected model gpt-5.5 to be cooling down, got %#v", state)
	}
	if state.LastError == nil || state.LastError.Code != "model_not_found" {
		t.Fatalf("expected LastError code model_not_found, got %#v", state.LastError)
	}

	reverseCandidates := []*Auth{auth2, auth1}
	nextPicked, errNextPick := selector.Pick(context.Background(), "codex", "gpt-5.5", opts, reverseCandidates)
	if errNextPick != nil || nextPicked == nil {
		t.Fatalf("second pick failed: %v", errNextPick)
	}
	if nextPicked.ID != "auth-e2e-2" {
		t.Fatalf("affinity was not released: got %s, want auth-e2e-2", nextPicked.ID)
	}
}

// TestCodexModelNotFound_SingleModelDoesNotMarkCredential (t46418) pins the
// incident shape: a fresh credential whose only ModelState is one
// model_not_found / model_not_in_accessible_catalog suspension must cool
// only that model. The credential itself stays active and available, so
// /v8/management/credentials/usage must not report status=error /
// unavailable=true for an otherwise healthy login.
func TestCodexModelNotFound_SingleModelDoesNotMarkCredential(t *testing.T) {
	previous := quotaCooldownDisabled.Load()
	quotaCooldownDisabled.Store(false)
	t.Cleanup(func() { quotaCooldownDisabled.Store(previous) })

	bodies := map[string]string{
		"plain model_not_found":   `{"error":{"type":"invalid_request_error","code":"model_not_found","message":"The model gpt-5.6-sol does not exist or you do not have access to it."}}`,
		"accessible catalog miss": `{"error":{"type":"invalid_request_error","code":"model_not_found","subreason":"model_not_in_accessible_catalog","message":"The model gpt-5.6-sol does not exist or you do not have access to it in your accessible catalog."}}`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			m := NewManager(nil, nil, nil)
			auth := &Auth{ID: "auth-mnf-fresh", Provider: "codex", Status: StatusActive}
			if _, errRegister := m.Register(context.Background(), auth); errRegister != nil {
				t.Fatalf("register auth: %v", errRegister)
			}
			resultErr := resultErrorFromError(&statusBearingError{status: http.StatusBadRequest, msg: body})
			if resultErr == nil || !isModelSupportResultError(resultErr) {
				t.Fatalf("resultErr = %#v, want model-support failure", resultErr)
			}
			model := "gpt-5.6-sol"
			m.MarkResult(context.Background(), Result{AuthID: auth.ID, Provider: auth.Provider, Model: model, Error: resultErr})

			updated, ok := m.GetByID(auth.ID)
			if !ok || updated == nil {
				t.Fatal("expected auth to be registered")
			}
			if updated.Status != StatusActive {
				t.Fatalf("auth.Status = %q, want %q", updated.Status, StatusActive)
			}
			if updated.StatusMessage != "" || updated.LastError != nil {
				t.Fatalf("auth summary overwritten: message=%q lastError=%#v", updated.StatusMessage, updated.LastError)
			}
			if updated.Unavailable || !updated.NextRetryAfter.IsZero() {
				t.Fatalf("auth.Unavailable/nextRetry = %v/%v, want false/zero", updated.Unavailable, updated.NextRetryAfter)
			}
			state := updated.ModelStates[model]
			if state == nil || !state.Unavailable || state.LastError == nil || state.LastError.Code != "model_not_found" {
				t.Fatalf("model state = %#v, want cooling model_not_found", state)
			}
			if remaining := time.Until(state.NextRetryAfter); remaining < 11*time.Hour || remaining > 13*time.Hour {
				t.Fatalf("expected ~12h model cooldown, got remaining=%v", remaining)
			}
			now := time.Now()
			if IsAuthAvailableForModel(updated, model, now) {
				t.Errorf("missing model must stay unavailable")
			}
			if !IsAuthAvailableForModel(updated, "gpt-6.3-astra", now) {
				t.Errorf("other models must stay available")
			}
			if !IsAuthAvailableForModel(updated, "", now) {
				t.Errorf("credential must stay available with no model")
			}
		})
	}
}

// TestCodexModelNotFound_CredentialScopedFailureStillBlocksCredential guards
// the opposite edge: a credential-scoped quota failure reported with a
// model_not_found body is a credential failure, not a model suspension, so
// the account-level block must still apply (the model-support exemption
// only applies to model-scoped reports).
func TestCodexModelNotFound_CredentialScopedFailureStillBlocksCredential(t *testing.T) {
	previous := quotaCooldownDisabled.Load()
	quotaCooldownDisabled.Store(false)
	t.Cleanup(func() { quotaCooldownDisabled.Store(previous) })

	m := NewManager(nil, nil, nil)
	auth := &Auth{ID: "auth-mnf-credscoped", Provider: "codex", Status: StatusActive}
	if _, errRegister := m.Register(context.Background(), auth); errRegister != nil {
		t.Fatalf("register auth: %v", errRegister)
	}
	quotaErr := &Error{Code: "rate_limit_exceeded", Message: "quota exhausted", HTTPStatus: http.StatusTooManyRequests, Retryable: true}
	retryAfter := time.Hour
	m.MarkResult(context.Background(), Result{
		AuthID: auth.ID, Provider: auth.Provider, Model: "gpt-5.6-sol",
		Error: quotaErr, CredentialScope: true, RetryAfter: &retryAfter,
	})
	updated, ok := m.GetByID(auth.ID)
	if !ok || updated == nil {
		t.Fatal("expected auth to be registered")
	}
	if updated.Status != StatusError || !updated.Unavailable {
		t.Fatalf("credential-scoped failure must block credential: status=%q unavailable=%v", updated.Status, updated.Unavailable)
	}
	if IsAuthAvailableForModel(updated, "gpt-6.3-astra", time.Now()) {
		t.Errorf("credential-scoped failure must block other models too")
	}
}

func TestCodexStructuredModelNotFound_DisableCooling(t *testing.T) {
	previous := quotaCooldownDisabled.Load()
	quotaCooldownDisabled.Store(false)
	t.Cleanup(func() { quotaCooldownDisabled.Store(previous) })

	m := NewManager(nil, nil, nil)
	auth := &Auth{
		ID:       "auth-codex-disable-cooling",
		Provider: "codex",
		Metadata: map[string]any{
			"disable_cooling": true,
		},
	}
	if _, errRegister := m.Register(context.Background(), auth); errRegister != nil {
		t.Fatalf("register auth: %v", errRegister)
	}

	rawErr := &statusBearingError{
		status: http.StatusBadRequest,
		msg:    `{"error":{"type":"invalid_request_error","code":"model_not_found","message":"The model gpt-5.5 does not exist or you do not have access to it."}}`,
	}
	resultErr := resultErrorFromError(rawErr)

	model := "gpt-5.5"
	m.MarkResult(context.Background(), Result{
		AuthID:   auth.ID,
		Provider: auth.Provider,
		Model:    model,
		Success:  false,
		Error:    resultErr,
	})

	updated, ok := m.GetByID(auth.ID)
	if !ok || updated == nil {
		t.Fatal("expected auth to be registered")
	}
	state := updated.ModelStates[model]
	if state == nil {
		t.Fatal("expected model state to be present")
	}
	if !state.NextRetryAfter.IsZero() {
		t.Fatalf("expected NextRetryAfter to be zero when disable_cooling=true, got %v", state.NextRetryAfter)
	}
}

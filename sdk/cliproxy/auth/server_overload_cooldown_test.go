package auth

import (
	"context"
	"net/http"
	"testing"
	"time"
)

const (
	overloadTestModel = "gpt-test"
	overloadTestBody  = `{"error":{"message":"Our servers are currently overloaded. Please try again later.","type":"service_unavailable_error","code":"server_is_overloaded"}}`
	overloadRetryHint = 6 * time.Minute
)

func newOverloadTestManager(t *testing.T, authIDs ...string) *Manager {
	t.Helper()
	previous := quotaCooldownDisabled.Load()
	quotaCooldownDisabled.Store(false)
	t.Cleanup(func() { quotaCooldownDisabled.Store(previous) })

	m := NewManager(nil, nil, nil)
	for _, id := range authIDs {
		if _, errRegister := m.Register(context.Background(), &Auth{ID: id, Provider: "codex"}); errRegister != nil {
			t.Fatalf("register %s: %v", id, errRegister)
		}
	}
	return m
}

func markOverload(m *Manager, authID string, status int) {
	hint := overloadRetryHint
	m.MarkResult(context.Background(), Result{
		AuthID:     authID,
		Provider:   "codex",
		Model:      overloadTestModel,
		Error:      resultErrorFromError(&statusBearingError{status: status, msg: overloadTestBody}),
		RetryAfter: &hint,
	})
}

func markOverloadSuccess(m *Manager, authID string) {
	m.MarkResult(context.Background(), Result{AuthID: authID, Provider: "codex", Model: overloadTestModel, Success: true})
}

// expireOverloadCooldown moves the credential's last overload into the past, as
// if its Retry-After window had elapsed before the next request picked it.
func expireOverloadCooldown(t *testing.T, m *Manager, authID string) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.auths[authID].ModelStates[overloadTestModel]
	if state == nil {
		t.Fatalf("no model state for %s", authID)
	}
	state.overloadAt = state.overloadAt.Add(-overloadRetryHint - time.Minute)
}

func overloadState(t *testing.T, m *Manager, authID string) *ModelState {
	t.Helper()
	updated, ok := m.GetByID(authID)
	if !ok || updated.ModelStates[overloadTestModel] == nil {
		t.Fatalf("no model state for %s", authID)
	}
	return updated.ModelStates[overloadTestModel]
}

func overloadSessionBinding(t *testing.T, m *Manager, authID string) SessionBindingDecision {
	t.Helper()
	updated, ok := m.GetByID(authID)
	if !ok {
		t.Fatalf("auth %s not registered", authID)
	}
	return SessionBindingForRequest(context.Background(), updated, overloadTestModel, time.Now(), SessionCredentialAvailability{})
}

func assertCooldownAbout(t *testing.T, state *ModelState, want time.Duration) {
	t.Helper()
	got := time.Until(state.NextRetryAfter)
	if got < want-time.Minute || got > want+time.Second {
		t.Fatalf("cooldown = %v, want about %v", got, want)
	}
}

func TestServerOverload_RepeatOnOneCredentialWhileSiblingServesEscalates(t *testing.T) {
	for _, status := range []int{http.StatusBadGateway, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			m := newOverloadTestManager(t, "throttled", "healthy")

			markOverload(m, "throttled", status)
			assertCooldownAbout(t, overloadState(t, m, "throttled"), overloadRetryHint)

			expireOverloadCooldown(t, m, "throttled")
			markOverloadSuccess(m, "healthy")
			markOverload(m, "throttled", status)

			assertCooldownAbout(t, overloadState(t, m, "throttled"), 2*overloadRetryHint)
			if got := overloadSessionBinding(t, m, "throttled"); got != SessionAllowRebind {
				t.Fatalf("session bound to a throttled credential: binding = %v, want SessionAllowRebind", got)
			}

			expireOverloadCooldown(t, m, "throttled")
			markOverloadSuccess(m, "healthy")
			markOverload(m, "throttled", status)
			assertCooldownAbout(t, overloadState(t, m, "throttled"), 4*overloadRetryHint)
		})
	}
}

func TestServerOverload_ProviderWideOverloadKeepsRetryAfter(t *testing.T) {
	m := newOverloadTestManager(t, "first", "second")

	markOverload(m, "first", http.StatusBadGateway)
	markOverload(m, "second", http.StatusBadGateway)
	expireOverloadCooldown(t, m, "first")
	markOverload(m, "first", http.StatusBadGateway)

	assertCooldownAbout(t, overloadState(t, m, "first"), overloadRetryHint)
	if got := overloadSessionBinding(t, m, "first"); got != SessionTemporarilyAvoid {
		t.Fatalf("provider-wide overload: binding = %v, want SessionTemporarilyAvoid", got)
	}
}

func TestServerOverload_SuccessResetsStreak(t *testing.T) {
	m := newOverloadTestManager(t, "throttled", "healthy")

	markOverload(m, "throttled", http.StatusBadGateway)
	markOverloadSuccess(m, "throttled")
	markOverloadSuccess(m, "healthy")
	markOverload(m, "throttled", http.StatusBadGateway)

	assertCooldownAbout(t, overloadState(t, m, "throttled"), overloadRetryHint)
}

func TestServerOverload_EscalationIsCapped(t *testing.T) {
	m := newOverloadTestManager(t, "throttled", "healthy")

	markOverload(m, "throttled", http.StatusBadGateway)
	for range 8 {
		expireOverloadCooldown(t, m, "throttled")
		markOverloadSuccess(m, "healthy")
		markOverload(m, "throttled", http.StatusBadGateway)
	}

	assertCooldownAbout(t, overloadState(t, m, "throttled"), accountOverloadCooldownMax)
}

func TestServerOverload_OtherBadGatewayKeepsRetryAfter(t *testing.T) {
	m := newOverloadTestManager(t, "flaky", "healthy")
	hint := overloadRetryHint
	gatewayErr := resultErrorFromError(&statusBearingError{status: http.StatusBadGateway, msg: "upstream connect error"})

	for range 2 {
		m.MarkResult(context.Background(), Result{AuthID: "flaky", Provider: "codex", Model: overloadTestModel, Error: gatewayErr, RetryAfter: &hint})
		markOverloadSuccess(m, "healthy")
	}

	assertCooldownAbout(t, overloadState(t, m, "flaky"), overloadRetryHint)
}

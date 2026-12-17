package auth

import (
	"net/http"
	"strings"
	"time"
)

// Some upstreams (OpenAI's Codex backend) throttle one account for hours while
// reporting a provider-wide "server_is_overloaded" with a Retry-After of a few
// minutes. Honoring only that hint re-selects the throttled credential each
// time it expires and fails one request per window. When the same credential
// is rejected again while another credential served the model in between, the
// throttle is account-specific: double the cooldown and let sessions rebind.

const (
	serverOverloadErrorCode    = "server_is_overloaded"
	accountOverloadErrorCode   = "account_overloaded"
	accountOverloadCooldownMax = 2 * time.Hour
)

func isServerOverloadResultError(err *Error) bool {
	if err == nil {
		return false
	}
	status := statusCodeFromResult(err)
	if status != http.StatusBadGateway && status != http.StatusServiceUnavailable {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(err.Code)) {
	case serverOverloadErrorCode, accountOverloadErrorCode:
		return true
	}
	return strings.Contains(strings.ToLower(err.Message), serverOverloadErrorCode)
}

func isAccountOverloadResultError(err *Error) bool {
	return err != nil && err.Code == accountOverloadErrorCode
}

// classifyAccountOverloadLocked relabels a repeated server overload as an
// account throttle when a sibling credential served the model since this
// credential's previous overload. Callers must hold m.mu.
func (m *Manager) classifyAccountOverloadLocked(auth *Auth, state *ModelState, modelKey string, err *Error) *Error {
	if !isServerOverloadResultError(err) || state == nil || state.overloadAt.IsZero() {
		return err
	}
	if !m.modelServedElsewhereSinceLocked(auth, modelKey, state.overloadAt) {
		return err
	}
	relabeled := cloneError(err)
	relabeled.Code = accountOverloadErrorCode
	return relabeled
}

func (m *Manager) modelServedElsewhereSinceLocked(auth *Auth, modelKey string, since time.Time) bool {
	for id, sibling := range m.auths {
		if sibling == nil || id == auth.ID || sibling.Provider != auth.Provider {
			continue
		}
		state := sibling.ModelStates[modelKey]
		if state != nil && state.Status == StatusActive && !state.Unavailable && state.UpdatedAt.After(since) {
			return true
		}
	}
	return false
}

// serverOverloadDeadline records the overload on the model state and returns
// the cooldown deadline: the provider hint, or twice the previous cooldown for
// an account throttle, capped at accountOverloadCooldownMax.
func serverOverloadDeadline(state *ModelState, err *Error, hinted time.Time, now time.Time) time.Time {
	if hinted.IsZero() || !isServerOverloadResultError(err) {
		return hinted
	}
	next := hinted
	if isAccountOverloadResultError(err) {
		escalated := now.Add(min(2*state.overloadCooldown, accountOverloadCooldownMax))
		if escalated.After(next) {
			next = escalated
		}
	}
	state.overloadAt = now
	state.overloadCooldown = next.Sub(now)
	return next
}

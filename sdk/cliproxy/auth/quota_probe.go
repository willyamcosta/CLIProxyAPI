package auth

import (
	"context"
	"net/http"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
)

// QuotaProber is implemented by executors that can read a credential's rate-limit windows
// without spending quota. Returned headers use the same form as model response headers;
// nil headers mean the credential cannot be described.
type QuotaProber interface {
	ProbeQuota(ctx context.Context, auth *Auth) (http.Header, error)
}

const (
	quotaProbeTick = time.Minute
	// quotaProbeMaxAge is how old a snapshot may get before an idle credential is probed.
	// Active credentials refresh their snapshot from every response and are never probed.
	quotaProbeMaxAge = 15 * time.Minute
)

// quotaProbeTracker spaces probes per credential, counting failed attempts too, and keeps
// a hung probe from being started twice.
type quotaProbeTracker struct {
	mu        sync.Mutex
	attempted map[string]time.Time
	inFlight  map[string]struct{}
}

type quotaProbeTarget struct {
	auth   *Auth
	prober QuotaProber
}

func newQuotaProbeTracker() *quotaProbeTracker {
	return &quotaProbeTracker{attempted: map[string]time.Time{}, inFlight: map[string]struct{}{}}
}

func (t *quotaProbeTracker) claim(authID string, observedAt, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, busy := t.inFlight[authID]; busy {
		return false
	}
	last := observedAt
	if attempted := t.attempted[authID]; attempted.After(last) {
		last = attempted
	}
	if now.Sub(last) < quotaProbeMaxAge {
		return false
	}
	t.inFlight[authID] = struct{}{}
	t.attempted[authID] = now
	return true
}

func (t *quotaProbeTracker) release(authID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.inFlight, authID)
}

// forgetExcept drops attempt history of credentials that no longer exist.
func (t *quotaProbeTracker) forgetExcept(authIDs map[string]struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for authID := range t.attempted {
		if _, exists := authIDs[authID]; !exists {
			delete(t.attempted, authID)
		}
	}
}

// StartQuotaProbe refreshes stale quota snapshots of idle credentials while quota-aware
// routing is active, so they are scored on current data before they serve a request.
// The loop stops when ctx is cancelled.
func (m *Manager) StartQuotaProbe(ctx context.Context) {
	if m == nil {
		return
	}
	go m.runQuotaProbe(ctx, newQuotaProbeTracker())
}

func (m *Manager) runQuotaProbe(ctx context.Context, tracker *quotaProbeTracker) {
	ticker := time.NewTicker(quotaProbeTick)
	defer ticker.Stop()
	var warner quotaRunwayWarner
	for {
		if isQuotaAwareSelector(m.Selector()) {
			now := time.Now()
			m.probeStaleQuotas(ctx, tracker, now)
			warner.observe(m.QuotaRunway(now))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *Manager) probeStaleQuotas(ctx context.Context, tracker *quotaProbeTracker, now time.Time) {
	for _, target := range m.quotaProbeTargets(tracker, now) {
		go m.probeQuota(ctx, tracker, target)
	}
}

// quotaProbeTargets claims the enabled credentials whose snapshot is stale and whose
// executor can probe them.
func (m *Manager) quotaProbeTargets(tracker *quotaProbeTracker, now time.Time) []quotaProbeTarget {
	m.mu.RLock()
	defer m.mu.RUnlock()
	present := make(map[string]struct{}, len(m.auths))
	var targets []quotaProbeTarget
	for authID, auth := range m.auths {
		present[authID] = struct{}{}
		if auth == nil || auth.Disabled || auth.Status == StatusDisabled || !ProviderSupportsQuotaObservation(auth.Provider) {
			continue
		}
		executor, ok := m.executorLocked(executorKeyFromAuth(auth))
		if !ok {
			continue
		}
		prober, ok := unwrapProviderExecutor(executor).(QuotaProber)
		if !ok || !tracker.claim(authID, auth.Quota.ObservedAt, now) {
			continue
		}
		targets = append(targets, quotaProbeTarget{auth: auth.Clone(), prober: prober})
	}
	tracker.forgetExcept(present)
	return targets
}

func (m *Manager) probeQuota(ctx context.Context, tracker *quotaProbeTracker, target quotaProbeTarget) {
	defer tracker.release(target.auth.ID)
	headers, errProbe := target.prober.ProbeQuota(ctx, target.auth)
	if errProbe != nil {
		log.WithFields(log.Fields{"auth_id": target.auth.ID, "provider": target.auth.Provider}).Debugf("quota probe failed: %v", errProbe)
		return
	}
	m.observeProbedQuota(target.auth.ID, target.auth.Provider, headers, time.Now())
}

// observeProbedQuota stores a probed snapshot unless the credential already holds a newer
// one, so snapshots only move forward in time.
func (m *Manager) observeProbedQuota(authID, provider string, headers http.Header, observedAt time.Time) {
	if len(headers) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	auth := m.auths[authID]
	if auth == nil || auth.Quota.ObservedAt.After(observedAt) {
		return
	}
	auth.Quota.ObserveResponseHeadersForProvider(provider, headers, observedAt)
}

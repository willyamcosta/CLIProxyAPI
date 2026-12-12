package auth

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

type fakeQuotaProbeExecutor struct {
	refreshMockExecutor
	probes  atomic.Int32
	headers http.Header
}

func (e *fakeQuotaProbeExecutor) ProbeQuota(context.Context, *Auth) (http.Header, error) {
	e.probes.Add(1)
	return e.headers, nil
}

func newQuotaProbeTestManager(t *testing.T, executor *fakeQuotaProbeExecutor, auths ...*Auth) *Manager {
	t.Helper()
	manager := NewManager(nil, &QuotaAwareSelector{}, nil)
	manager.RegisterExecutor(executor)
	for _, auth := range auths {
		if _, errRegister := manager.Register(context.Background(), auth); errRegister != nil {
			t.Fatalf("Register(%s) error = %v", auth.ID, errRegister)
		}
	}
	return manager
}

// runQuotaProbeSweep runs one sweep synchronously so the test observes its effects.
func runQuotaProbeSweep(manager *Manager, tracker *quotaProbeTracker, now time.Time) {
	for _, target := range manager.quotaProbeTargets(tracker, now) {
		manager.probeQuota(context.Background(), tracker, target)
	}
}

func TestQuotaProbe_RefreshesOnlyStaleCredentialSnapshots(t *testing.T) {
	now := time.Now()
	executor := &fakeQuotaProbeExecutor{
		refreshMockExecutor: refreshMockExecutor{id: "codex"},
		headers:             http.Header{"X-Codex-Primary-Used-Percent": {"40"}, "X-Codex-Primary-Window-Minutes": {"300"}, "X-Codex-Primary-Reset-At": {"4102444800"}},
	}
	fresh := &Auth{ID: "fresh", Provider: "codex", Status: StatusActive, Quota: QuotaState{ObservedAt: now.Add(-time.Minute), Signals: map[string]string{"X-Codex-Primary-Used-Percent": "5"}}}
	idle := &Auth{ID: "idle", Provider: "codex", Status: StatusActive}
	manager := newQuotaProbeTestManager(t, executor, fresh, idle)

	runQuotaProbeSweep(manager, newQuotaProbeTracker(), now)

	if got := executor.probes.Load(); got != 1 {
		t.Fatalf("probes = %d, want 1 (only the idle credential)", got)
	}
	probed, _ := manager.GetByID("idle")
	if got := probed.Quota.Signals["X-Codex-Primary-Used-Percent"]; got != "40" {
		t.Fatalf("idle Used-Percent = %q, want 40", got)
	}
	kept, _ := manager.GetByID("fresh")
	if got := kept.Quota.Signals["X-Codex-Primary-Used-Percent"]; got != "5" {
		t.Fatalf("fresh Used-Percent = %q, want 5 (not probed)", got)
	}
}

func TestQuotaProbe_SpacesRetriesAfterUnusableProbe(t *testing.T) {
	now := time.Now()
	executor := &fakeQuotaProbeExecutor{refreshMockExecutor: refreshMockExecutor{id: "codex"}}
	manager := newQuotaProbeTestManager(t, executor, &Auth{ID: "idle", Provider: "codex", Status: StatusActive})
	tracker := newQuotaProbeTracker()

	runQuotaProbeSweep(manager, tracker, now)
	runQuotaProbeSweep(manager, tracker, now.Add(quotaProbeTick))
	if got := executor.probes.Load(); got != 1 {
		t.Fatalf("probes within max age = %d, want 1", got)
	}
	runQuotaProbeSweep(manager, tracker, now.Add(quotaProbeMaxAge))
	if got := executor.probes.Load(); got != 2 {
		t.Fatalf("probes after max age = %d, want 2", got)
	}
}

func TestQuotaProbe_ActiveOnlyForQuotaAwareRouting(t *testing.T) {
	if !isQuotaAwareSelector(&QuotaAwareSelector{}) {
		t.Fatal("quota-aware selector not detected")
	}
	affinity := NewSessionAffinitySelectorWithConfig(SessionAffinityConfig{Fallback: &QuotaAwareSelector{}, TTL: time.Minute})
	t.Cleanup(affinity.Stop)
	if !isQuotaAwareSelector(affinity) {
		t.Fatal("quota-aware fallback behind session affinity not detected")
	}
	if isQuotaAwareSelector(&RoundRobinSelector{}) {
		t.Fatal("round-robin detected as quota-aware")
	}
}

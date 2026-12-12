package auth

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

const (
	quotaTestShortWindow = 5 * time.Hour
	quotaTestLongWindow  = 7 * 24 * time.Hour
)

var quotaTestNow = time.Date(2030, 3, 4, 13, 34, 0, 0, time.UTC)

type quotaTestWindow struct {
	usedPercent float64
	length      time.Duration
	resetIn     time.Duration
}

// quotaTestAuth builds a credential whose snapshot carries a short and a long window in
// the Codex header form, with absolute reset times.
func quotaTestAuth(id string, now time.Time, short, long quotaTestWindow) *Auth {
	signals := map[string]string{}
	for prefix, window := range map[string]quotaTestWindow{"X-Codex-Primary-": short, "X-Codex-Secondary-": long} {
		signals[prefix+"Used-Percent"] = strconv.FormatFloat(window.usedPercent, 'f', -1, 64)
		signals[prefix+"Window-Minutes"] = strconv.FormatInt(int64(window.length/time.Minute), 10)
		signals[prefix+"Reset-At"] = strconv.FormatInt(now.Add(window.resetIn).Unix(), 10)
	}
	return &Auth{ID: id, Status: StatusActive, Quota: QuotaState{ObservedAt: now, Signals: signals}}
}

func shortWindow(usedPercent float64, resetIn time.Duration) quotaTestWindow {
	return quotaTestWindow{usedPercent: usedPercent, length: quotaTestShortWindow, resetIn: resetIn}
}

func longWindow(usedPercent float64, resetIn time.Duration) quotaTestWindow {
	return quotaTestWindow{usedPercent: usedPercent, length: quotaTestLongWindow, resetIn: resetIn}
}

func newQuotaTestSelector(now time.Time) *QuotaAwareSelector {
	return &QuotaAwareSelector{nowFunc: func() time.Time { return now }}
}

func pickQuotaIDs(t *testing.T, selector *QuotaAwareSelector, auths []*Auth, picks int) []string {
	t.Helper()
	ids := make([]string, 0, picks)
	for range picks {
		got, err := selector.Pick(context.Background(), "quota-test", "", cliproxyexecutor.Options{}, auths)
		if err != nil {
			t.Fatalf("Pick() error = %v", err)
		}
		ids = append(ids, got.ID)
	}
	return ids
}

func assertAllPicks(t *testing.T, ids []string, want string) {
	t.Helper()
	for i, id := range ids {
		if id != want {
			t.Fatalf("pick %d = %q, want %q (all picks %v)", i, id, want, ids)
		}
	}
}

func TestQuotaAwareSelector_PrefersWindowWithMostQuotaExpiringUnused(t *testing.T) {
	t.Parallel()
	now := quotaTestNow
	auths := []*Auth{
		// 18% of the short window left, resetting in 9 minutes: 15 points under pace.
		quotaTestAuth("expiring-short", now, shortWindow(82, 9*time.Minute), longWindow(13, 163*time.Hour)),
		// Full short window open with an hour left: 80 points under pace.
		quotaTestAuth("idle-open", now, shortWindow(0, time.Hour), longWindow(12, 158*time.Hour+36*time.Minute)),
		// 95% of the short window left with 4h25m to go: 7 points under pace.
		quotaTestAuth("weekly-overspent", now, shortWindow(5, 4*time.Hour+25*time.Minute), longWindow(32, 155*time.Hour+26*time.Minute)),
		quotaTestAuth("short-exhausted", now, shortWindow(100, 2*time.Hour), longWindow(31, 6*24*time.Hour)),
	}

	assertAllPicks(t, pickQuotaIDs(t, newQuotaTestSelector(now), auths, 4), "idle-open")
}

func TestQuotaAwareSelector_DrainsUnderusedOpenWindowBeforeUnopenedOne(t *testing.T) {
	t.Parallel()
	now := quotaTestNow
	auths := []*Auth{
		{ID: "unobserved", Status: StatusActive},
		quotaTestAuth("underused", now, shortWindow(10, 30*time.Minute), longWindow(0, 6*24*time.Hour)),
	}

	assertAllPicks(t, pickQuotaIDs(t, newQuotaTestSelector(now), auths, 3), "underused")
}

func TestQuotaAwareSelector_SkipsCredentialBelowFloorWhileAnotherRemains(t *testing.T) {
	t.Parallel()
	now := quotaTestNow
	auths := []*Auth{
		// Huge weekly surplus would win, but the short window is nearly exhausted.
		quotaTestAuth("near-limit", now, shortWindow(98, 2*time.Hour), longWindow(0, time.Hour)),
		quotaTestAuth("overspent", now, shortWindow(50, 4*time.Hour), longWindow(60, 6*24*time.Hour)),
	}

	assertAllPicks(t, pickQuotaIDs(t, newQuotaTestSelector(now), auths, 3), "overspent")
}

func TestQuotaAwareSelector_TreatsWindowPastResetAsFresh(t *testing.T) {
	t.Parallel()
	now := quotaTestNow
	auths := []*Auth{
		// Snapshot says exhausted, but that window already reset.
		quotaTestAuth("reset", now, shortWindow(100, -time.Minute), longWindow(0, 7*24*time.Hour)),
		quotaTestAuth("overspent", now, shortWindow(90, 4*time.Hour), longWindow(50, 6*24*time.Hour)),
	}

	assertAllPicks(t, pickQuotaIDs(t, newQuotaTestSelector(now), auths, 3), "reset")
}

func TestQuotaAwareSelector_RotatesWhenNoQuotaSignals(t *testing.T) {
	t.Parallel()
	auths := []*Auth{{ID: "b"}, {ID: "a"}, {ID: "c"}}

	got := pickQuotaIDs(t, newQuotaTestSelector(quotaTestNow), auths, 4)
	want := []string{"a", "b", "c", "a"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("picks = %v, want %v", got, want)
		}
	}
}

func TestQuotaAwareSelector_RotatesWhenEveryCredentialIsBelowFloor(t *testing.T) {
	t.Parallel()
	now := quotaTestNow
	auths := []*Auth{
		quotaTestAuth("a", now, shortWindow(99, time.Hour), longWindow(10, 6*24*time.Hour)),
		quotaTestAuth("b", now, shortWindow(99, time.Hour), longWindow(10, 6*24*time.Hour)),
	}

	got := pickQuotaIDs(t, newQuotaTestSelector(now), auths, 2)
	if got[0] != "a" || got[1] != "b" {
		t.Fatalf("picks = %v, want [a b]", got)
	}
}

func TestQuotaAwareSelector_AnchorsRelativeResetToObservation(t *testing.T) {
	t.Parallel()
	now := quotaTestNow
	stale := &Auth{ID: "stale", Status: StatusActive, Quota: QuotaState{
		// Exhausted 10 minutes ago with 5 minutes to reset: the window has since reset.
		ObservedAt: now.Add(-10 * time.Minute),
		Signals: map[string]string{
			"X-Codex-Primary-Used-Percent":        "100",
			"X-Codex-Primary-Window-Minutes":      "300",
			"X-Codex-Primary-Reset-After-Seconds": "300",
		},
	}}
	overspent := quotaTestAuth("overspent", now, shortWindow(90, 4*time.Hour), longWindow(50, 6*24*time.Hour))

	assertAllPicks(t, pickQuotaIDs(t, newQuotaTestSelector(now), []*Auth{stale, overspent}, 3), "stale")
}

func TestManagerPickNext_QuotaAwareSelectorUsesObservedQuota(t *testing.T) {
	const provider = "quota-aware-manager-test"
	now := time.Now()
	manager := NewManager(nil, &QuotaAwareSelector{}, nil)
	manager.RegisterExecutor(&refreshMockExecutor{id: provider})
	auths := []*Auth{
		quotaTestAuth("cred-a-overspent", now, shortWindow(90, 4*time.Hour), longWindow(50, 6*24*time.Hour)),
		quotaTestAuth("cred-b-underused", now, shortWindow(10, time.Hour), longWindow(5, 6*24*time.Hour)),
	}
	for _, auth := range auths {
		auth.Provider = provider
		registry.GetGlobalRegistry().RegisterClient(auth.ID, provider, []*registry.ModelInfo{{ID: "quota-model"}})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })
		if _, errRegister := manager.Register(context.Background(), auth); errRegister != nil {
			t.Fatalf("Register(%s) error = %v", auth.ID, errRegister)
		}
	}

	for range 3 {
		picked, _, errPick := manager.pickNext(context.Background(), provider, "quota-model", cliproxyexecutor.Options{}, nil)
		if errPick != nil {
			t.Fatalf("pickNext() error = %v", errPick)
		}
		if picked.ID != "cred-b-underused" {
			t.Fatalf("pickNext() = %q, want cred-b-underused", picked.ID)
		}
	}
}

// claudeQuotaTestAuth builds a credential carrying Claude unified 5h/7d utilization fractions.
func claudeQuotaTestAuth(id string, now time.Time, shortUsed float64, shortResetIn time.Duration, longUsed float64, longResetIn time.Duration) *Auth {
	signals := map[string]string{
		"Anthropic-Ratelimit-Unified-5h-Utilization": strconv.FormatFloat(shortUsed, 'f', -1, 64),
		"Anthropic-Ratelimit-Unified-5h-Reset":       strconv.FormatInt(now.Add(shortResetIn).Unix(), 10),
		"Anthropic-Ratelimit-Unified-7d-Utilization": strconv.FormatFloat(longUsed, 'f', -1, 64),
		"Anthropic-Ratelimit-Unified-7d-Reset":       strconv.FormatInt(now.Add(longResetIn).Unix(), 10),
	}
	return &Auth{ID: id, Status: StatusActive, Quota: QuotaState{ObservedAt: now, Signals: signals}}
}

func TestQuotaAwareSelector_ScoresClaudeUnifiedWindows(t *testing.T) {
	t.Parallel()
	now := quotaTestNow
	auths := []*Auth{
		claudeQuotaTestAuth("claude-overspent", now, 0.2, 4*time.Hour, 0.6, 6*24*time.Hour),
		claudeQuotaTestAuth("claude-underused", now, 0.1, 30*time.Minute, 0.05, 6*24*time.Hour),
	}

	assertAllPicks(t, pickQuotaIDs(t, newQuotaTestSelector(now), auths, 3), "claude-underused")
}

func TestQuotaAwareSelector_TreatsClaudeOverageUtilizationAsExhausted(t *testing.T) {
	t.Parallel()
	now := quotaTestNow
	auths := []*Auth{
		// 7d utilization past 1.0 means overage is being consumed: below the floor.
		claudeQuotaTestAuth("claude-overage", now, 0, time.Hour, 1.02, time.Hour),
		claudeQuotaTestAuth("claude-overspent", now, 0.5, 4*time.Hour, 0.6, 6*24*time.Hour),
	}

	assertAllPicks(t, pickQuotaIDs(t, newQuotaTestSelector(now), auths, 3), "claude-overspent")
}

// Regression: a weekly window over pace must not hide a short window about to reset with
// most of its quota unused; that quota is lost at reset while the weekly budget is not.
func TestQuotaAwareSelector_SpendsShortWindowExpiringUnusedDespiteWeeklyOverPace(t *testing.T) {
	t.Parallel()
	now := quotaTestNow
	auths := []*Auth{
		// 95% of the 5h window left, resetting in 41 minutes; weekly 22 points over pace.
		quotaTestAuth("expiring-unused", now, shortWindow(5, 41*time.Minute), longWindow(32, 152*time.Hour)),
		// 5h window on pace; weekly only 7 points over pace.
		quotaTestAuth("on-pace", now, shortWindow(20, 4*time.Hour+8*time.Minute), longWindow(15, 155*time.Hour)),
	}

	assertAllPicks(t, pickQuotaIDs(t, newQuotaTestSelector(now), auths, 3), "expiring-unused")
}

// Codex reports an unopened window as unused with a full window until reset. Scored as an
// open window, it would look increasingly under-used as the snapshot ages.
func TestQuotaAwareSelector_ScoresUnopenedWindowAsFreshWhenSnapshotAges(t *testing.T) {
	t.Parallel()
	now := quotaTestNow
	observed := now.Add(-40 * time.Minute)
	unopened := quotaTestAuth("unopened", observed, shortWindow(0, quotaTestShortWindow), longWindow(60, 6*24*time.Hour))
	underused := quotaTestAuth("underused", now, shortWindow(85, 30*time.Minute), longWindow(60, 6*24*time.Hour))

	// Scored as open, unopened's short window would be ~13 points under pace; fresh, it is 0,
	// below underused's 5. Both weekly windows are far over pace and do not decide.
	assertAllPicks(t, pickQuotaIDs(t, newQuotaTestSelector(now), []*Auth{unopened, underused}, 3), "underused")
}

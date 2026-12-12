package auth

import (
	"context"
	"math"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

const (
	// quotaAwareFloorPercent stops routing to a credential before the upstream rejects it,
	// so the last few percent are not spent on a request that ends in a 429 and a retry.
	quotaAwareFloorPercent = 3.0
	// quotaAwareTieTolerance groups credentials whose scores differ by less than this many
	// percentage points; the group is served round-robin so near-equal credentials, and
	// credentials without quota signals, share load instead of collapsing onto one.
	quotaAwareTieTolerance = 2.0
)

// QuotaAwareSelector spends quota that would otherwise expire unused. Each window scores how
// far its remaining quota is above what an even pace would leave before its reset, and a
// credential scores its most urgent window: a 5h window resetting soon with most of its
// quota left outranks a weekly window running ahead of pace, because the 5h quota is lost at
// reset while the weekly budget is spent either way once the pool is busy. Unopened and
// already reset windows score zero, so under-used open windows are drained first and idle
// credentials keep their windows unopened, which staggers resets. Credentials below the
// floor on any window are skipped while another candidate remains.
type QuotaAwareSelector struct {
	rotation RoundRobinSelector
	nowFunc  func() time.Time
}

// quotaAwareScore is a credential's routing score; eligible is false below the floor.
type quotaAwareScore struct {
	surplus  float64
	eligible bool
	// deciding is the index of the window that set surplus, or -1 when there is none.
	deciding int
}

// Pick selects the credential with the most spendable quota surplus.
func (s *QuotaAwareSelector) Pick(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, auths []*Auth) (*Auth, error) {
	if isAntigravityPromptCacheKeepalive(provider, auths, opts) {
		return nil, unboundKeepaliveError()
	}
	now := s.now()
	available, err := getSelectorAvailableAuths(ctx, auths, provider, model, now)
	if err != nil {
		return nil, err
	}
	available = preferCodexWebsocketAuths(ctx, provider, available)
	return s.rotation.rotate(provider, model, quotaAwareLeaders(available, now)), nil
}

// isQuotaAwareSelector reports whether selector, or the fallback of a session-affinity
// wrapper, is the quota-aware strategy.
func isQuotaAwareSelector(selector Selector) bool {
	if affinity, ok := selector.(*SessionAffinitySelector); ok && affinity != nil {
		selector = affinity.fallback
	}
	_, ok := selector.(*QuotaAwareSelector)
	return ok
}

func (s *QuotaAwareSelector) now() time.Time {
	if s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now()
}

// quotaAwareLeaders returns the ID-ordered candidates scoring within the tie tolerance of
// the best eligible score. When every candidate is below the floor all of them are
// returned, leaving the decision to upstream responses and cooldown handling.
func quotaAwareLeaders(available []*Auth, now time.Time) []*Auth {
	scores := make([]quotaAwareScore, len(available))
	best := math.Inf(-1)
	for i, auth := range available {
		scores[i] = scoreQuotaWindows(observedQuotaWindows(auth.Quota), now)
		if scores[i].eligible && scores[i].surplus > best {
			best = scores[i].surplus
		}
	}
	if math.IsInf(best, -1) {
		return available
	}
	leaders := make([]*Auth, 0, len(available))
	for i, auth := range available {
		if scores[i].eligible && scores[i].surplus >= best-quotaAwareTieTolerance {
			leaders = append(leaders, auth)
		}
	}
	return leaders
}

// scoreQuotaWindows scores a credential by its most urgent window. A window's surplus is its
// remaining percentage minus what an even pace would leave at this point of the window, so
// it is positive when quota will expire unused at the current pace and negative when the
// window is being spent faster than it refills. A window past its reset, or not opened yet,
// is fresh and scores zero.
func scoreQuotaWindows(windows []quotaWindow, now time.Time) quotaAwareScore {
	score := quotaAwareScore{eligible: true, deciding: -1}
	for i, window := range windows {
		surplus := 0.0
		if window.resetAt.After(now) {
			if window.remainingPercent < quotaAwareFloorPercent {
				return quotaAwareScore{deciding: i}
			}
			if !window.unopened {
				surplus = window.remainingPercent - evenPaceRemainingPercent(window, now)
			}
		}
		if i == 0 || surplus > score.surplus {
			score.surplus = surplus
			score.deciding = i
		}
	}
	return score
}

// evenPaceRemainingPercent is the percentage a window would still hold at now if it were
// spent evenly from opening to reset.
func evenPaceRemainingPercent(window quotaWindow, now time.Time) float64 {
	if window.length <= 0 {
		return window.remainingPercent
	}
	fraction := float64(window.resetAt.Sub(now)) / float64(window.length)
	return 100 * math.Min(fraction, 1)
}

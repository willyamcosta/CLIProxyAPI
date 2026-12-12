package auth

import (
	"context"
	"math"
	"strconv"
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

// quotaWindowPrefixes names the credential-level rate-limit windows captured in
// QuotaState.Signals. Codex reports a short (5h) and a long (weekly) window as primary and
// secondary; the selector does not assume which is which and reads each window's length.
var quotaWindowPrefixes = []string{"X-Codex-Primary-", "X-Codex-Secondary-"}

// QuotaAwareSelector spends quota that would otherwise expire unused. Each credential is
// scored by how far each of its rate-limit windows is below an even spending pace; the
// credential whose tightest window has the most surplus wins. An unopened or already reset
// window scores zero, so under-used open windows are drained first and idle credentials
// keep their windows unopened, which staggers resets. Credentials below the floor on any
// window are skipped while another candidate remains.
type QuotaAwareSelector struct {
	rotation RoundRobinSelector
	nowFunc  func() time.Time
}

// quotaWindow is one observed rate-limit window of a credential.
type quotaWindow struct {
	remainingPercent float64
	length           time.Duration
	resetAt          time.Time
}

// quotaAwareScore is a credential's routing score; eligible is false below the floor.
type quotaAwareScore struct {
	surplus  float64
	eligible bool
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

// scoreQuotaWindows scores a credential by its tightest window. A window's surplus is its
// remaining percentage minus what an even pace would leave at this point of the window, so
// it is positive when quota will expire unused at the current pace and negative when the
// window is being spent faster than it refills. A window past its reset is fresh and
// scores zero, the same as a window that opens with the next request.
func scoreQuotaWindows(windows []quotaWindow, now time.Time) quotaAwareScore {
	score := quotaAwareScore{eligible: true}
	for i, window := range windows {
		surplus := 0.0
		if window.resetAt.After(now) {
			if window.remainingPercent < quotaAwareFloorPercent {
				return quotaAwareScore{}
			}
			surplus = window.remainingPercent - evenPaceRemainingPercent(window, now)
		}
		if i == 0 || surplus < score.surplus {
			score.surplus = surplus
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

// observedQuotaWindows parses the windows present in a passive quota snapshot.
func observedQuotaWindows(quota QuotaState) []quotaWindow {
	windows := make([]quotaWindow, 0, len(quotaWindowPrefixes))
	for _, prefix := range quotaWindowPrefixes {
		if window, ok := parseQuotaWindow(quota, prefix); ok {
			windows = append(windows, window)
		}
	}
	return windows
}

func parseQuotaWindow(quota QuotaState, prefix string) (quotaWindow, bool) {
	used, errUsed := strconv.ParseFloat(quota.Signals[prefix+"Used-Percent"], 64)
	resetAt, okReset := quotaWindowResetAt(quota, prefix)
	if errUsed != nil || !okReset || used < 0 || used > 100 {
		return quotaWindow{}, false
	}
	window := quotaWindow{remainingPercent: 100 - used, resetAt: resetAt}
	if minutes, errMinutes := strconv.ParseInt(quota.Signals[prefix+"Window-Minutes"], 10, 64); errMinutes == nil && minutes > 0 {
		window.length = time.Duration(minutes) * time.Minute
	}
	return window, true
}

// quotaWindowResetAt prefers the absolute reset time; the relative form is anchored to the
// moment the snapshot was observed, not to now, so an old snapshot does not drift forward.
func quotaWindowResetAt(quota QuotaState, prefix string) (time.Time, bool) {
	if unix, errUnix := strconv.ParseInt(quota.Signals[prefix+"Reset-At"], 10, 64); errUnix == nil && unix > 0 {
		return time.Unix(unix, 0), true
	}
	seconds, errSeconds := strconv.ParseInt(quota.Signals[prefix+"Reset-After-Seconds"], 10, 64)
	if errSeconds != nil || seconds < 0 || quota.ObservedAt.IsZero() {
		return time.Time{}, false
	}
	return quota.ObservedAt.Add(time.Duration(seconds) * time.Second), true
}

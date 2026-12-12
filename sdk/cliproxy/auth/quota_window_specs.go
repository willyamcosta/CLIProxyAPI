package auth

import (
	"math"
	"strconv"
	"time"
)

// quotaWindow is one observed rate-limit window of a credential.
type quotaWindow struct {
	remainingPercent float64
	length           time.Duration
	resetAt          time.Time
	// unopened marks a window no request has started: Codex reports it as unused with a
	// full window until reset, a reset time that only stays current while it is re-observed.
	unopened bool
}

// quotaUnopenedSlack absorbs rounding between the observation time and a reported reset.
const quotaUnopenedSlack = time.Minute

// quotaWindowSpec locates one credential-level window in QuotaState.Signals. Keys are
// canonical header names because collectQuotaSignals canonicalizes them.
type quotaWindowSpec struct {
	usedKey       string
	usedScale     float64
	resetAtKey    string
	resetAfterKey string
	lengthKey     string
	fixedLength   time.Duration
}

// quotaWindowSpecs lists the credential-level windows understood by quota-aware routing.
// Codex reports its short (5h) and long (weekly) windows as primary and secondary with their
// own length; Claude reports utilization as a fraction for fixed 5h and 7d windows.
// Model-scoped Claude windows (7d_oi, 7d_sonnet) are excluded: they limit one model family,
// not the credential.
var quotaWindowSpecs = []quotaWindowSpec{
	codexQuotaWindowSpec("X-Codex-Primary-"),
	codexQuotaWindowSpec("X-Codex-Secondary-"),
	claudeQuotaWindowSpec("5h", 5*time.Hour),
	claudeQuotaWindowSpec("7d", 7*24*time.Hour),
}

func codexQuotaWindowSpec(prefix string) quotaWindowSpec {
	return quotaWindowSpec{
		usedKey:       prefix + "Used-Percent",
		usedScale:     1,
		resetAtKey:    prefix + "Reset-At",
		resetAfterKey: prefix + "Reset-After-Seconds",
		lengthKey:     prefix + "Window-Minutes",
	}
}

func claudeQuotaWindowSpec(name string, length time.Duration) quotaWindowSpec {
	prefix := "Anthropic-Ratelimit-Unified-" + name + "-"
	return quotaWindowSpec{
		usedKey:     prefix + "Utilization",
		usedScale:   100,
		resetAtKey:  prefix + "Reset",
		fixedLength: length,
	}
}

// observedQuotaWindows parses the windows present in a passive quota snapshot.
func observedQuotaWindows(quota QuotaState) []quotaWindow {
	windows := make([]quotaWindow, 0, 2)
	for _, spec := range quotaWindowSpecs {
		if window, ok := spec.parse(quota); ok {
			windows = append(windows, window)
		}
	}
	return windows
}

func (spec quotaWindowSpec) parse(quota QuotaState) (quotaWindow, bool) {
	used, errUsed := strconv.ParseFloat(quota.Signals[spec.usedKey], 64)
	resetAt, okReset := spec.resetAt(quota)
	if errUsed != nil || !okReset || used < 0 || math.IsNaN(used) {
		return quotaWindow{}, false
	}
	// Claude utilization can exceed 1 when overage is consumed; past 100% nothing remains.
	usedPercent := math.Min(used*spec.usedScale, 100)
	window := quotaWindow{remainingPercent: 100 - usedPercent, length: spec.length(quota), resetAt: resetAt}
	window.unopened = usedPercent == 0 && window.length > 0 && !quota.ObservedAt.IsZero() &&
		resetAt.Sub(quota.ObservedAt) >= window.length-quotaUnopenedSlack
	return window, true
}

func (spec quotaWindowSpec) length(quota QuotaState) time.Duration {
	if spec.fixedLength > 0 {
		return spec.fixedLength
	}
	minutes, errMinutes := strconv.ParseInt(quota.Signals[spec.lengthKey], 10, 64)
	if errMinutes != nil || minutes <= 0 {
		return 0
	}
	return time.Duration(minutes) * time.Minute
}

// resetAt prefers the absolute reset time; the relative form is anchored to the moment the
// snapshot was observed, not to now, so an old snapshot does not drift forward.
func (spec quotaWindowSpec) resetAt(quota QuotaState) (time.Time, bool) {
	if unix, errUnix := strconv.ParseInt(quota.Signals[spec.resetAtKey], 10, 64); errUnix == nil && unix > 0 {
		return time.Unix(unix, 0), true
	}
	if spec.resetAfterKey == "" || quota.ObservedAt.IsZero() {
		return time.Time{}, false
	}
	seconds, errSeconds := strconv.ParseInt(quota.Signals[spec.resetAfterKey], 10, 64)
	if errSeconds != nil || seconds < 0 {
		return time.Time{}, false
	}
	return quota.ObservedAt.Add(time.Duration(seconds) * time.Second), true
}

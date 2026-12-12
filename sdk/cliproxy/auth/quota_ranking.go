package auth

import (
	"math"
	"sort"
	"time"
)

// QuotaAwareRank is how quota-aware routing ranks a credential among the credentials of the
// same provider and priority tier, from the same scoring the selector uses.
type QuotaAwareRank struct {
	Score                 float64 `json:"score"`
	DecidingWindowMinutes int64   `json:"deciding_window_minutes,omitempty"`
	BelowFloor            bool    `json:"below_floor"`
	Unavailable           bool    `json:"unavailable"`
	Priority              int     `json:"priority"`
	// Rank is the 1-based position among eligible credentials of the tier; 0 when unranked.
	Rank int `json:"rank"`
	// NextPick marks the credentials new sessions rotate across: eligible, in the provider's
	// highest tier with an eligible credential, and within the tie tolerance of its best.
	NextPick bool `json:"next_pick"`
	surplus  float64
}

type quotaRankTier struct {
	provider string
	priority int
}

func scoreQuotaAwareRank(auth *Auth, windows []quotaWindow, now time.Time) QuotaAwareRank {
	score := scoreQuotaWindows(windows, now)
	rank := QuotaAwareRank{
		Score:      math.Round(score.surplus*10) / 10,
		BelowFloor: !score.eligible,
		Priority:   authPriority(auth),
		surplus:    score.surplus,
	}
	if blocked, _, _ := isAuthBlockedForModel(auth, "", now); blocked {
		rank.Unavailable = true
	}
	// A fresh window scores zero without deciding anything; leaving the window unset lets
	// clients say that no window has opened.
	if score.deciding >= 0 && windowIsOpen(windows[score.deciding], now) {
		rank.DecidingWindowMinutes = int64(windows[score.deciding].length / time.Minute)
	}
	return rank
}

func windowIsOpen(window quotaWindow, now time.Time) bool {
	return !window.unopened && window.resetAt.After(now)
}

// rankQuotaAwareCredentials ranks every tier; only each provider's highest tier with an
// eligible credential receives requests, so only it carries next picks.
func rankQuotaAwareCredentials(credentials []CredentialQuotaForecast) {
	tiers := map[quotaRankTier][]*QuotaAwareRank{}
	topPriority := map[string]int{}
	for i := range credentials {
		rank := &credentials[i].QuotaAware
		if rank.BelowFloor || rank.Unavailable {
			continue
		}
		provider := credentials[i].Provider
		tier := quotaRankTier{provider: provider, priority: rank.Priority}
		tiers[tier] = append(tiers[tier], rank)
		if top, seen := topPriority[provider]; !seen || rank.Priority > top {
			topPriority[provider] = rank.Priority
		}
	}
	for tier, ranks := range tiers {
		sort.SliceStable(ranks, func(i, j int) bool { return ranks[i].surplus > ranks[j].surplus })
		isTop := topPriority[tier.provider] == tier.priority
		for position, rank := range ranks {
			rank.Rank = position + 1
			rank.NextPick = isTop && rank.surplus >= ranks[0].surplus-quotaAwareTieTolerance
		}
	}
}

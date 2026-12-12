package auth

import (
	"testing"
	"time"
)

func quotaRankByIndex(t *testing.T, runway QuotaRunway, manager *Manager) map[string]QuotaAwareRank {
	t.Helper()
	ranks := map[string]QuotaAwareRank{}
	for _, credential := range runway.Credentials {
		for _, auth := range manager.List() {
			if auth.EnsureIndex() == credential.AuthIndex {
				ranks[auth.ID] = credential.QuotaAware
			}
		}
	}
	return ranks
}

func TestQuotaRunway_RanksTierLikeTheSelector(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	expiring := quotaTestAuth("expiring", now, shortWindow(5, 41*time.Minute), longWindow(32, 152*time.Hour))
	tied := quotaTestAuth("tied", now, shortWindow(6, 41*time.Minute), longWindow(32, 152*time.Hour))
	onPace := quotaTestAuth("on-pace", now, shortWindow(20, 4*time.Hour+8*time.Minute), longWindow(15, 155*time.Hour))
	exhausted := quotaTestAuth("exhausted", now, shortWindow(99, time.Hour), longWindow(40, 150*time.Hour))
	unobserved := &Auth{ID: "unobserved", Status: StatusActive}
	manager := registerRunwayTestAuths(t, expiring, tied, onPace, exhausted, unobserved)

	runway := manager.QuotaRunway(now)
	ranks := quotaRankByIndex(t, runway, manager)

	if !runway.QuotaAwareActive {
		t.Fatal("quota_aware_active = false with a quota-aware selector")
	}
	for id, want := range map[string]struct {
		rank     int
		nextPick bool
	}{"expiring": {1, true}, "tied": {2, true}, "unobserved": {3, false}, "on-pace": {4, false}} {
		if got := ranks[id]; got.Rank != want.rank || got.NextPick != want.nextPick {
			t.Fatalf("%s rank = %+v, want rank %d next_pick %t", id, got, want.rank, want.nextPick)
		}
	}
	if got := ranks["expiring"]; got.DecidingWindowMinutes != 300 || got.Score < 70 {
		t.Fatalf("expiring = %+v, want its 5h window deciding a high score", got)
	}
	if got := ranks["unobserved"]; got.DecidingWindowMinutes != 0 {
		t.Fatalf("unobserved deciding window = %d, want none", got.DecidingWindowMinutes)
	}
	if got := ranks["exhausted"]; !got.BelowFloor || got.Rank != 0 || got.NextPick {
		t.Fatalf("exhausted = %+v, want below the floor and unranked", got)
	}
}

func TestQuotaRunway_LeavesDecidingWindowUnsetForFreshWindows(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	manager := registerRunwayTestAuths(t, quotaTestAuth("fresh", now, shortWindow(0, quotaTestShortWindow), longWindow(60, 6*24*time.Hour)))

	got := quotaRankByIndex(t, manager.QuotaRunway(now), manager)["fresh"]

	if got.Score != 0 || got.DecidingWindowMinutes != 0 {
		t.Fatalf("fresh = %+v, want score 0 with no deciding window", got)
	}
}

func TestQuotaRunway_OnlyTopTierCarriesNextPicks(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	preferred := quotaTestAuth("preferred", now, shortWindow(90, 4*time.Hour), longWindow(50, 150*time.Hour))
	preferred.Attributes = map[string]string{"priority": "10"}
	fallback := quotaTestAuth("fallback", now, shortWindow(5, 30*time.Minute), longWindow(5, 150*time.Hour))
	manager := registerRunwayTestAuths(t, preferred, fallback)

	ranks := quotaRankByIndex(t, manager.QuotaRunway(now), manager)

	if got := ranks["preferred"]; got.Priority != 10 || got.Rank != 1 || !got.NextPick {
		t.Fatalf("preferred = %+v, want the only next pick despite its lower score", got)
	}
	if got := ranks["fallback"]; got.Rank != 1 || got.NextPick {
		t.Fatalf("fallback = %+v, want ranked first in its tier but not a next pick", got)
	}
}

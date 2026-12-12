package auth

import (
	"context"
	"math"
	"testing"
	"time"
)

func registerRunwayTestAuths(t *testing.T, auths ...*Auth) *Manager {
	t.Helper()
	manager := NewManager(nil, &QuotaAwareSelector{}, nil)
	for _, auth := range auths {
		auth.Provider = "codex"
		if _, errRegister := manager.Register(context.Background(), auth); errRegister != nil {
			t.Fatalf("Register(%s) error = %v", auth.ID, errRegister)
		}
	}
	return manager
}

func assertNear(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 0.01 {
		t.Fatalf("%s = %.4f, want %.4f", name, got, want)
	}
}

func TestQuotaRunway_ProjectsPoolExhaustionFromWindowAverageBurn(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	// Both weekly windows opened 9h ago with 31% and 13% used.
	manager := registerRunwayTestAuths(t,
		quotaTestAuth("heavy", now, shortWindow(0, 4*time.Hour), longWindow(31, quotaTestLongWindow-9*time.Hour)),
		quotaTestAuth("light", now, shortWindow(0, 4*time.Hour), longWindow(13, quotaTestLongWindow-9*time.Hour)),
	)

	runway := manager.QuotaRunway(now)

	if len(runway.Providers) != 1 || len(runway.Credentials) != 2 {
		t.Fatalf("runway = %d providers, %d credentials; want 1, 2", len(runway.Providers), len(runway.Credentials))
	}
	pool := runway.Providers[0]
	assertNear(t, "pool remaining", pool.RemainingPercent, 156)
	assertNear(t, "pool burn", pool.BurnPercentPerHour, 44.0/9)
	if pool.ExhaustsAt == nil || !pool.ExhaustsBeforeReset {
		t.Fatalf("pool exhausts_at = %v, before reset = %t; want a time before the weekly reset", pool.ExhaustsAt, pool.ExhaustsBeforeReset)
	}
	assertNear(t, "pool hours left", pool.ExhaustsAt.Sub(now).Hours(), 156/(44.0/9))
}

func TestQuotaRunway_OmitsExhaustionWhenWindowResetsFirst(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	// Short window opened 4h ago with 40% used resets in 1h, long before it would run out.
	manager := registerRunwayTestAuths(t, quotaTestAuth("steady", now, shortWindow(40, time.Hour), longWindow(1, quotaTestLongWindow-24*time.Hour)))

	short := manager.QuotaRunway(now).Credentials[0].Windows[0]

	assertNear(t, "short burn", short.BurnPercentPerHour, 10)
	if short.ExhaustsAt != nil {
		t.Fatalf("short exhausts_at = %v, want nil because the window resets first", short.ExhaustsAt)
	}
}

func TestQuotaRunway_ReportsWindowPastResetAsFresh(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	manager := registerRunwayTestAuths(t, quotaTestAuth("reset", now, shortWindow(100, -time.Minute), longWindow(50, 3*24*time.Hour)))

	short := manager.QuotaRunway(now).Credentials[0].Windows[0]

	if short.RemainingPercent != 100 || short.BurnPercentPerHour != 0 || short.ExhaustsAt != nil {
		t.Fatalf("reset window forecast = %+v, want fresh and idle", short)
	}
}

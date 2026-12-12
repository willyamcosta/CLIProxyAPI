package auth

import (
	"sort"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
)

// quotaBurnMinElapsed avoids extrapolating a burn rate from the first minutes of a window,
// where one request moves the average by tens of percent per hour.
const quotaBurnMinElapsed = 10 * time.Minute

// QuotaWindowForecast describes one rate-limit window of a credential at the current burn.
type QuotaWindowForecast struct {
	LengthMinutes      int64      `json:"length_minutes"`
	RemainingPercent   float64    `json:"remaining_percent"`
	BurnPercentPerHour float64    `json:"burn_percent_per_hour"`
	ResetAt            time.Time  `json:"reset_at"`
	ExhaustsAt         *time.Time `json:"exhausts_at,omitempty"`
}

// CredentialQuotaForecast lists the observed windows of one credential.
type CredentialQuotaForecast struct {
	AuthIndex  string                `json:"auth_index"`
	Name       string                `json:"name,omitempty"`
	Provider   string                `json:"provider"`
	ObservedAt time.Time             `json:"observed_at"`
	Windows    []QuotaWindowForecast `json:"windows"`
	QuotaAware QuotaAwareRank        `json:"quota_aware"`
}

// ProviderQuotaRunway aggregates the longest window of every observed credential of a
// provider. Percentages are summed as if credentials had equal capacity, which holds within
// one plan and is an approximation across plans.
type ProviderQuotaRunway struct {
	Provider            string     `json:"provider"`
	Credentials         int        `json:"credentials"`
	RemainingPercent    float64    `json:"remaining_percent"`
	BurnPercentPerHour  float64    `json:"burn_percent_per_hour"`
	EarliestResetAt     time.Time  `json:"earliest_reset_at"`
	ExhaustsAt          *time.Time `json:"exhausts_at,omitempty"`
	ExhaustsBeforeReset bool       `json:"exhausts_before_reset"`
}

// QuotaRunway is the quota forecast for all credentials with observed rate-limit windows.
type QuotaRunway struct {
	GeneratedAt time.Time `json:"generated_at"`
	// QuotaAwareActive reports whether quota-aware routing currently selects credentials;
	// ranks are computed either way so they can be previewed before switching.
	QuotaAwareActive bool                      `json:"quota_aware_active"`
	Providers        []ProviderQuotaRunway     `json:"providers"`
	Credentials      []CredentialQuotaForecast `json:"credentials"`
}

// QuotaRunway forecasts when each observed credential and each provider pool runs out at
// the average burn of the current windows.
func (m *Manager) QuotaRunway(now time.Time) QuotaRunway {
	runway := QuotaRunway{GeneratedAt: now, Providers: []ProviderQuotaRunway{}, Credentials: []CredentialQuotaForecast{}}
	if m == nil {
		return runway
	}
	runway.QuotaAwareActive = isQuotaAwareSelector(m.Selector())
	for _, auth := range m.List() {
		if auth == nil || auth.Disabled || auth.Status == StatusDisabled || !ProviderSupportsQuotaObservation(auth.Provider) {
			continue
		}
		windows := observedQuotaWindows(auth.Quota)
		forecast := credentialQuotaForecast(auth, windows, now)
		forecast.QuotaAware = scoreQuotaAwareRank(auth, windows, now)
		runway.Credentials = append(runway.Credentials, forecast)
	}
	sort.Slice(runway.Credentials, func(i, j int) bool { return runway.Credentials[i].AuthIndex < runway.Credentials[j].AuthIndex })
	rankQuotaAwareCredentials(runway.Credentials)
	runway.Providers = providerQuotaRunways(runway.Credentials, now)
	return runway
}

func credentialQuotaForecast(auth *Auth, windows []quotaWindow, now time.Time) CredentialQuotaForecast {
	forecast := CredentialQuotaForecast{
		AuthIndex:  auth.EnsureIndex(),
		Name:       strings.TrimSpace(auth.FileName),
		Provider:   auth.Provider,
		ObservedAt: auth.Quota.ObservedAt,
		Windows:    make([]QuotaWindowForecast, 0, len(windows)),
	}
	for _, window := range windows {
		forecast.Windows = append(forecast.Windows, forecastQuotaWindow(window, now))
	}
	return forecast
}

// forecastQuotaWindow derives the burn as the average since the window opened. A window
// past its reset is reported as fresh and idle.
func forecastQuotaWindow(window quotaWindow, now time.Time) QuotaWindowForecast {
	forecast := QuotaWindowForecast{LengthMinutes: int64(window.length / time.Minute), RemainingPercent: window.remainingPercent, ResetAt: window.resetAt}
	if !window.resetAt.After(now) {
		forecast.RemainingPercent = 100
		forecast.ResetAt = time.Time{}
		return forecast
	}
	elapsed := now.Sub(window.resetAt.Add(-window.length))
	if window.length <= 0 || elapsed < quotaBurnMinElapsed {
		return forecast
	}
	forecast.BurnPercentPerHour = (100 - window.remainingPercent) / elapsed.Hours()
	forecast.ExhaustsAt = exhaustionTime(forecast.RemainingPercent, forecast.BurnPercentPerHour, now, window.resetAt)
	return forecast
}

// exhaustionTime returns when remaining runs out at burn, or nil when the window resets first.
func exhaustionTime(remaining, burn float64, now, resetAt time.Time) *time.Time {
	if burn <= 0 {
		return nil
	}
	at := now.Add(time.Duration(remaining / burn * float64(time.Hour)))
	if !resetAt.IsZero() && !at.Before(resetAt) {
		return nil
	}
	return &at
}

func providerQuotaRunways(credentials []CredentialQuotaForecast, now time.Time) []ProviderQuotaRunway {
	byProvider := map[string]*ProviderQuotaRunway{}
	for _, credential := range credentials {
		longest, ok := longestQuotaWindow(credential.Windows)
		if !ok {
			continue
		}
		pool := byProvider[credential.Provider]
		if pool == nil {
			pool = &ProviderQuotaRunway{Provider: credential.Provider}
			byProvider[credential.Provider] = pool
		}
		pool.Credentials++
		pool.RemainingPercent += longest.RemainingPercent
		pool.BurnPercentPerHour += longest.BurnPercentPerHour
		if !longest.ResetAt.IsZero() && (pool.EarliestResetAt.IsZero() || longest.ResetAt.Before(pool.EarliestResetAt)) {
			pool.EarliestResetAt = longest.ResetAt
		}
	}
	pools := make([]ProviderQuotaRunway, 0, len(byProvider))
	for _, pool := range byProvider {
		if pool.BurnPercentPerHour > 0 {
			at := now.Add(time.Duration(pool.RemainingPercent / pool.BurnPercentPerHour * float64(time.Hour)))
			pool.ExhaustsAt = &at
			pool.ExhaustsBeforeReset = !pool.EarliestResetAt.IsZero() && at.Before(pool.EarliestResetAt)
		}
		pools = append(pools, *pool)
	}
	sort.Slice(pools, func(i, j int) bool { return pools[i].Provider < pools[j].Provider })
	return pools
}

func longestQuotaWindow(windows []QuotaWindowForecast) (QuotaWindowForecast, bool) {
	var longest QuotaWindowForecast
	found := false
	for _, window := range windows {
		if !found || window.LengthMinutes > longest.LengthMinutes {
			longest, found = window, true
		}
	}
	return longest, found
}

// quotaRunwayWarner logs when a provider pool starts or stops being projected to run out
// before its earliest long-window reset; it logs transitions, not every evaluation.
type quotaRunwayWarner struct {
	exhausting map[string]bool
}

func (w *quotaRunwayWarner) observe(runway QuotaRunway) {
	if w.exhausting == nil {
		w.exhausting = map[string]bool{}
	}
	for _, pool := range runway.Providers {
		if pool.ExhaustsBeforeReset == w.exhausting[pool.Provider] {
			continue
		}
		w.exhausting[pool.Provider] = pool.ExhaustsBeforeReset
		fields := log.Fields{"provider": pool.Provider, "credentials": pool.Credentials, "remaining_percent": pool.RemainingPercent, "burn_percent_per_hour": pool.BurnPercentPerHour}
		if pool.ExhaustsBeforeReset {
			log.WithFields(fields).Warnf("quota pool projected to run out at %s, before its earliest reset at %s", pool.ExhaustsAt.Format(time.RFC3339), pool.EarliestResetAt.Format(time.RFC3339))
			continue
		}
		log.WithFields(fields).Info("quota pool no longer projected to run out before its reset")
	}
}

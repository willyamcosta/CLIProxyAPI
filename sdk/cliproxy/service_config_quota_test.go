package cliproxy

import (
	"testing"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestQuotaAwareRoutingSelector(t *testing.T) {
	for _, configured := range []string{"quota-aware", " Quota-Aware ", "qa"} {
		state := normalizedRoutingRuntimeState(&internalconfig.Config{
			Routing: internalconfig.RoutingConfig{Strategy: configured},
		})
		if state.strategy != "quota-aware" {
			t.Fatalf("strategy(%q) = %q, want quota-aware", configured, state.strategy)
		}
		if _, ok := newRoutingSelector(state).(*coreauth.QuotaAwareSelector); !ok {
			t.Fatalf("selector(%q) type = %T, want *auth.QuotaAwareSelector", configured, newRoutingSelector(state))
		}
	}
}

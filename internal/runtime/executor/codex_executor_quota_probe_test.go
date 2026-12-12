package executor

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

const codexUsageProbeTestBody = `{
	"plan_type": "team",
	"rate_limit": {
		"allowed": true,
		"limit_reached": false,
		"primary_window": {"used_percent": 82, "limit_window_seconds": 18000, "reset_after_seconds": 540, "reset_at": 1900000540},
		"secondary_window": {"used_percent": 13, "limit_window_seconds": 604800, "reset_after_seconds": 587000, "reset_at": 1900587000}
	}
}`

func TestCodexExecutorProbeQuota_ReadsUsageWindowsWithOAuthIdentity(t *testing.T) {
	requests := make(chan *http.Request, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Clone(context.Background())
		if _, errWrite := io.WriteString(w, codexUsageProbeTestBody); errWrite != nil {
			t.Errorf("write usage response: %v", errWrite)
		}
	}))
	t.Cleanup(server.Close)

	headers, errProbe := NewCodexExecutor(&config.Config{}).ProbeQuota(context.Background(), codexOAuthTestAuth(server.URL+"/backend-api/codex"))
	if errProbe != nil {
		t.Fatalf("ProbeQuota() error = %v", errProbe)
	}
	req := <-requests
	if req.Method != http.MethodGet || req.URL.Path != "/backend-api/wham/usage" {
		t.Fatalf("probe request = %s %s, want GET /backend-api/wham/usage", req.Method, req.URL.Path)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer oauth-token" {
		t.Fatalf("Authorization = %q, want the OAuth access token", got)
	}
	if got := req.Header.Get("Chatgpt-Account-Id"); got != "acct" {
		t.Fatalf("Chatgpt-Account-Id = %q, want acct", got)
	}
	want := map[string]string{
		"X-Codex-Primary-Used-Percent":     "82",
		"X-Codex-Primary-Window-Minutes":   "300",
		"X-Codex-Primary-Reset-At":         "1900000540",
		"X-Codex-Secondary-Used-Percent":   "13",
		"X-Codex-Secondary-Window-Minutes": "10080",
		"X-Codex-Plan-Type":                "team",
	}
	for name, value := range want {
		if got := headers.Get(name); got != value {
			t.Fatalf("%s = %q, want %q", name, got, value)
		}
	}
}

func TestCodexExecutorProbeQuota_SkipsCredentialsTheUsageEndpointCannotDescribe(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("probe reached upstream for a credential it should skip")
	}))
	t.Cleanup(server.Close)
	executor := NewCodexExecutor(&config.Config{})

	for name, auth := range map[string]*cliproxyauth.Auth{
		"api key":         codexAPIKeyTestAuth(server.URL + "/backend-api/codex"),
		"custom base url": codexOAuthTestAuth(server.URL + "/v1"),
	} {
		headers, errProbe := executor.ProbeQuota(context.Background(), auth)
		if errProbe != nil || headers != nil {
			t.Fatalf("%s: ProbeQuota() = %v, %v; want nil, nil", name, headers, errProbe)
		}
	}
}

func TestCodexExecutorProbeQuota_ReportsUpstreamRejection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)

	headers, errProbe := NewCodexExecutor(&config.Config{}).ProbeQuota(context.Background(), codexOAuthTestAuth(server.URL+"/backend-api/codex"))
	if errProbe == nil || headers != nil {
		t.Fatalf("ProbeQuota() = %v, %v; want an error", headers, errProbe)
	}
}

// The service registers CodexAutoExecutor, so the probe must be reachable through it.
func TestCodexAutoExecutorProbeQuota_DelegatesToHTTPExecutor(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if _, errWrite := io.WriteString(w, codexUsageProbeTestBody); errWrite != nil {
			t.Errorf("write usage response: %v", errWrite)
		}
	}))
	t.Cleanup(server.Close)

	var registered cliproxyauth.ProviderExecutor = NewCodexAutoExecutor(&config.Config{})
	prober, ok := registered.(cliproxyauth.QuotaProber)
	if !ok {
		t.Fatal("CodexAutoExecutor does not implement QuotaProber")
	}
	headers, errProbe := prober.ProbeQuota(context.Background(), codexOAuthTestAuth(server.URL+"/backend-api/codex"))
	if errProbe != nil || headers.Get("X-Codex-Primary-Used-Percent") != "82" {
		t.Fatalf("ProbeQuota() = %v, %v; want the usage windows", headers, errProbe)
	}
}

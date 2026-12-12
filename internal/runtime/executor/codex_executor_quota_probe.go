package executor

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const (
	codexDefaultBackendBaseURL = "https://chatgpt.com/backend-api/codex"
	codexUsageProbePath        = "/wham/usage"
	// codexUsageProbeMaxBody bounds the probe body; real responses are a few KiB.
	codexUsageProbeMaxBody = 1 << 20
)

// ProbeQuota reads the credential's current rate-limit windows from the ChatGPT usage
// endpoint without spending quota. It returns nil headers for credentials the endpoint
// cannot describe: API-key credentials and custom upstream base URLs.
func (e *CodexExecutor) ProbeQuota(ctx context.Context, auth *cliproxyauth.Auth) (http.Header, error) {
	usageURL, token, accountID, ok := codexUsageProbeTarget(auth)
	if !ok {
		return nil, nil
	}
	req, errRequest := http.NewRequestWithContext(ctx, http.MethodGet, usageURL, nil)
	if errRequest != nil {
		return nil, fmt.Errorf("codex quota probe: build request: %w", errRequest)
	}
	e.applyCodexUsageProbeHeaders(req, auth, token, accountID)
	resp, errDo := helps.NewUtlsHTTPClient(ctx, e.cfg, auth, 0).Do(req)
	if errDo != nil {
		return nil, fmt.Errorf("codex quota probe: %w", errDo)
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Errorf("codex quota probe: close response body: %v", errClose)
		}
	}()
	body, errRead := io.ReadAll(io.LimitReader(resp.Body, codexUsageProbeMaxBody))
	if errRead != nil {
		return nil, fmt.Errorf("codex quota probe: read response: %w", errRead)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, statusErr{code: resp.StatusCode, msg: fmt.Sprintf("codex quota probe: unexpected status %d", resp.StatusCode)}
	}
	return helps.ParseCodexUsageResponseHeaders(body), nil
}

// ProbeQuota delegates to the HTTP executor; the usage endpoint has no websocket form.
func (e *CodexAutoExecutor) ProbeQuota(ctx context.Context, auth *cliproxyauth.Auth) (http.Header, error) {
	if e == nil || e.httpExec == nil {
		return nil, fmt.Errorf("codex auto executor: http executor is nil")
	}
	return e.httpExec.ProbeQuota(ctx, auth)
}

// codexUsageProbeTarget resolves the usage URL and the original OAuth identity. The probe
// always uses the OAuth access token, like ChatGPT Alpha Search, because the usage
// endpoint describes the ChatGPT account rather than a SIWC partition.
func codexUsageProbeTarget(auth *cliproxyauth.Auth) (usageURL, token, accountID string, ok bool) {
	if auth == nil || auth.Metadata == nil || codexAuthUsesAPIKey(auth) {
		return "", "", "", false
	}
	token, _ = auth.Metadata["access_token"].(string)
	accountID, _ = auth.Metadata["account_id"].(string)
	if strings.TrimSpace(token) == "" {
		return "", "", "", false
	}
	baseURL := strings.TrimRight(strings.TrimSpace(auth.Attributes["base_url"]), "/")
	if baseURL == "" {
		baseURL = codexDefaultBackendBaseURL
	}
	backendRoot, isCodexBackend := strings.CutSuffix(baseURL, "/codex")
	if !isCodexBackend || !strings.HasSuffix(backendRoot, "/backend-api") {
		return "", "", "", false
	}
	return backendRoot + codexUsageProbePath, token, strings.TrimSpace(accountID), true
}

func (e *CodexExecutor) applyCodexUsageProbeHeaders(req *http.Request, auth *cliproxyauth.Auth, token, accountID string) {
	userAgent, _ := codexHeaderDefaults(e.cfg, auth)
	if userAgent == "" {
		userAgent = codexUserAgent
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Originator", codexOriginator)
	req.Header.Set("Accept", "application/json")
	if accountID != "" {
		req.Header.Set("Chatgpt-Account-Id", accountID)
	}
}

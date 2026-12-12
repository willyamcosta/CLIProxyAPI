package helps

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
)

// ParseCodexUsageResponseHeaders converts a ChatGPT /wham/usage response into the
// X-Codex-* header form that response observations store, so a probed snapshot and a
// snapshot captured from a model response are read the same way. The payload nests each
// window as rate_limit.{primary,secondary}_window with its length in seconds.
func ParseCodexUsageResponseHeaders(body []byte) http.Header {
	root := util.ParseGJSONBytesNoCopy(body)
	rateLimit := firstCodexQuotaResult(root, "rate_limit", "rate_limits.rate_limit")
	if !rateLimit.Exists() || !rateLimit.IsObject() {
		return nil
	}
	headers := make(http.Header)
	hasWindow := false
	for _, name := range []string{"primary", "secondary"} {
		if addCodexUsageWindowHeaders(headers, "X-Codex-"+strings.ToUpper(name[:1])+name[1:]+"-", rateLimit.Get(name+"_window")) {
			hasWindow = true
		}
	}
	if !hasWindow {
		return nil
	}
	setCodexQuotaScalarHeaderFromResult(headers, "X-Codex-Allowed", rateLimit, "allowed")
	setCodexQuotaScalarHeaderFromResult(headers, "X-Codex-Limit-Reached", rateLimit, "limit_reached")
	if planType := firstCodexQuotaResultString(root, "plan_type", "rate_limits.plan_type"); validCodexQuotaEventText(planType) {
		headers.Set("X-Codex-Plan-Type", planType)
	}
	return headers
}

func addCodexUsageWindowHeaders(headers http.Header, prefix string, window ojson.Result) bool {
	if !window.Exists() || !window.IsObject() {
		return false
	}
	used := window.Get("used_percent")
	lengthSeconds := window.Get("limit_window_seconds").Int()
	resetAt := window.Get("reset_at").Int()
	resetAfter := window.Get("reset_after_seconds")
	if !used.Exists() || used.Float() < 0 || used.Float() > 100 || lengthSeconds <= 0 {
		return false
	}
	if resetAt <= 0 && (!resetAfter.Exists() || resetAfter.Int() < 0) {
		return false
	}
	headers.Set(prefix+"Used-Percent", strconv.FormatFloat(used.Float(), 'f', -1, 64))
	headers.Set(prefix+"Window-Minutes", strconv.FormatInt(lengthSeconds/60, 10))
	if resetAt > 0 {
		headers.Set(prefix+"Reset-At", strconv.FormatInt(resetAt, 10))
	}
	if resetAfter.Exists() && resetAfter.Int() >= 0 {
		headers.Set(prefix+"Reset-After-Seconds", strconv.FormatInt(resetAfter.Int(), 10))
	}
	return true
}

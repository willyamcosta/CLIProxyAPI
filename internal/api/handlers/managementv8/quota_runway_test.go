package managementv8

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/gin-gonic/gin"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestGetQuotaRunwayHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	manager := coreauth.NewManager(nil, &coreauth.QuotaAwareSelector{}, nil)
	now := time.Now()
	auth := &coreauth.Auth{ID: "codex-a.json", FileName: "codex-a.json", Provider: "codex", Status: coreauth.StatusActive, Quota: coreauth.QuotaState{
		ObservedAt: now,
		Signals: map[string]string{
			"X-Codex-Secondary-Used-Percent":   "30",
			"X-Codex-Secondary-Window-Minutes": "10080",
			"X-Codex-Secondary-Reset-At":       strconv.FormatInt(now.Add(158*time.Hour).Unix(), 10),
		},
	}}
	if _, errRegister := manager.Register(context.Background(), auth); errRegister != nil {
		t.Fatal(errRegister)
	}
	engine := gin.New()
	engine.GET("/v8/management/routing/quota-runway", NewHandler(manager).GetQuotaRunway)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v8/management/routing/quota-runway", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body coreauth.QuotaRunway
	if errDecode := json.Unmarshal(rec.Body.Bytes(), &body); errDecode != nil {
		t.Fatalf("decode body: %v", errDecode)
	}
	if len(body.Providers) != 1 || body.Providers[0].Provider != "codex" || !body.Providers[0].ExhaustsBeforeReset {
		t.Fatalf("providers = %+v, want a codex pool projected to run out before reset", body.Providers)
	}
	if len(body.Credentials) != 1 || body.Credentials[0].Name != "codex-a.json" {
		t.Fatalf("credentials = %+v, want codex-a.json", body.Credentials)
	}
}

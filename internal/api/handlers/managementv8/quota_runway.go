package managementv8

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// GetQuotaRunway reports each observed credential's rate-limit windows with their average
// burn, and when each provider pool runs out at that burn.
func (h *Handler) GetQuotaRunway(c *gin.Context) {
	if h == nil || h.authManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "core auth manager unavailable"})
		return
	}
	c.JSON(http.StatusOK, h.authManager.QuotaRunway(time.Now()))
}

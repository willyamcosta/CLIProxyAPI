package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
)

// serveManagementPanelFile serves the control panel with a content-hash ETag and without
// Last-Modified. Store-built deployments (e.g. Nix) give every build the same mtime, so an
// mtime validator answers 304 to a browser holding an older panel indefinitely.
func serveManagementPanelFile(c *gin.Context, filePath string) {
	content, errRead := os.ReadFile(filePath)
	if errRead != nil {
		log.WithError(errRead).Error("failed to read management control panel asset")
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	sum := sha256.Sum256(content)
	c.Header("ETag", `"`+hex.EncodeToString(sum[:16])+`"`)
	c.Header("Cache-Control", "no-cache")
	// A zero modtime makes ServeContent skip Last-Modified and If-Modified-Since.
	http.ServeContent(c.Writer, c.Request, filepath.Base(filePath), time.Time{}, bytes.NewReader(content))
}

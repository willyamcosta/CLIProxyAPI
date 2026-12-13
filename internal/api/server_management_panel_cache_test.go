package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Store-built deployments (e.g. Nix) give every panel build the same mtime, so a browser
// revalidating an older panel must still receive the new one.
func TestManagementControlPanelRevalidatesByContentWhenMtimeIsUnchanged(t *testing.T) {
	staticDir := t.TempDir()
	t.Setenv("MANAGEMENT_STATIC_PATH", staticDir)
	panelPath := filepath.Join(staticDir, "management.html")
	storeMtime := time.Unix(1, 0)
	writePanel := func(content string) {
		t.Helper()
		if err := os.WriteFile(panelPath, []byte(content), 0o600); err != nil {
			t.Fatalf("write panel: %v", err)
		}
		if err := os.Chtimes(panelPath, storeMtime, storeMtime); err != nil {
			t.Fatalf("set panel mtime: %v", err)
		}
	}
	server := newTestServer(t)
	get := func(header http.Header) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/management.html", nil)
		req.Header = header
		rr := httptest.NewRecorder()
		server.engine.ServeHTTP(rr, req)
		return rr
	}

	writePanel("<html>old panel</html>")
	first := get(http.Header{})
	if first.Code != http.StatusOK || first.Body.String() != "<html>old panel</html>" {
		t.Fatalf("first load = %d %q", first.Code, first.Body.String())
	}
	revalidation := http.Header{}
	if lastModified := first.Header().Get("Last-Modified"); lastModified != "" {
		revalidation.Set("If-Modified-Since", lastModified)
	}
	if etag := first.Header().Get("ETag"); etag != "" {
		revalidation.Set("If-None-Match", etag)
	}

	if unchanged := get(revalidation.Clone()); unchanged.Code != http.StatusNotModified {
		t.Fatalf("revalidating the same panel = %d, want 304", unchanged.Code)
	}
	writePanel("<html>new panel</html>")
	updated := get(revalidation)
	if updated.Code != http.StatusOK || updated.Body.String() != "<html>new panel</html>" {
		t.Fatalf("revalidating after an update = %d %q, want 200 with the new panel", updated.Code, updated.Body.String())
	}
}

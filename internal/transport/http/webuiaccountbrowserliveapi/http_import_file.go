package webuiaccountbrowserliveapi

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/accountbrowserview"
)

const maxCookieUploadBytes = 32 * 1024 * 1024

type fileImportRequest struct {
	ScopeRequest
	// Browser selects the source browser whose Safe Storage key decrypts the
	// uploaded database. It is not the target runtime.
	Browser string `json:"browser"`
	Domain  string `json:"domain"`
	URL     string `json:"url"`
	Data    string `json:"data"`
}

// serveImportFile accepts a user-selected Cookies database, decrypts it on the
// host and writes the cookies into the running profile through DevTools. It is
// the fallback for macOS App Data protection, which blocks the service from
// reading another browser's profile directly.
func (h *Handler) serveImportFile(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeHTTP(w, r) {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCookieUploadBytes))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "browser_import_file_too_large")
		return
	}
	var request fileImportRequest
	if decodeStrictSingleJSON(body, &request) != nil {
		writeError(w, http.StatusBadRequest, "invalid_browser_import_file")
		return
	}
	scope, err := resolveScope(r.Context(), h.scopeResolver, request.ScopeRequest)
	if err != nil {
		writeScopeError(w, err)
		return
	}
	browser, ok := normalizeBrowserChoice(request.Browser)
	if !ok || strings.TrimSpace(browser) == "" {
		writeError(w, http.StatusBadRequest, "invalid_browser_scope")
		return
	}
	domain, ok := normalizeImportDomain(request.Domain)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_browser_scope")
		return
	}
	if request.URL != "" && accountbrowserview.ValidateNavigateTarget(request.URL) != nil {
		writeError(w, http.StatusBadRequest, "invalid_browser_url")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(request.Data)
	if err != nil || len(raw) == 0 || len(raw) > maxCookieUploadBytes {
		writeError(w, http.StatusBadRequest, "invalid_browser_import_file")
		return
	}
	temp, err := os.CreateTemp("", "aih-cookie-upload-")
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "browser_import_unavailable")
		return
	}
	name := temp.Name()
	if _, err = temp.Write(raw); err == nil {
		err = temp.Chmod(0o600)
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(name)
		writeError(w, http.StatusServiceUnavailable, "browser_import_unavailable")
		return
	}
	defer os.Remove(name)

	provider, ok := h.runtime.(interface {
		ImportCookiesFile(ctx context.Context, profileDir, databasePath, browserID, domain, openURL string) (int, int, error)
	})
	if !ok {
		writeError(w, http.StatusNotImplemented, "browser_import_unavailable")
		return
	}
	imported, skipped, err := provider.ImportCookiesFile(
		r.Context(), profileDirForScope(scope), name, browser, domain, request.URL,
	)
	if err != nil {
		if errors.Is(err, accountbrowserview.ErrImportBusy) {
			writeError(w, http.StatusConflict, "browser_import_busy")
			return
		}
		code := accountbrowserview.PublicImportErrorCode(err)
		if code == "" {
			code = "browser_import_failed"
		}
		writeError(w, http.StatusUnprocessableEntity, code)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"imported": imported,
		"skipped":  skipped,
	})
}

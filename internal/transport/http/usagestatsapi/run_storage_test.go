package usagestatsapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRunStorageRequestBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, method, query string
		auth                bool
		status              int
		code                string
	}{
		{"unauthorized", http.MethodGet, "", false, 401, "unauthorized"},
		{"write prohibited", http.MethodPost, "", true, 405, "method_not_allowed"},
		{"delete prohibited", http.MethodDelete, "", true, 405, "method_not_allowed"},
		{"unknown", http.MethodGet, "?other=90", true, 400, "invalid_retention_preview"},
		{"repeated", http.MethodGet, "?days=90&days=30", true, 400, "invalid_retention_preview"},
		{"zero", http.MethodGet, "?days=0", true, 400, "invalid_retention_preview"},
		{"too large", http.MethodGet, "?days=3651", true, 400, "invalid_retention_preview"},
		{"noncanonical", http.MethodGet, "?days=090", true, 400, "invalid_retention_preview"},
		{"malformed", http.MethodGet, "?days=%ZZ", true, 400, "invalid_retention_preview"},
		{"valid missing database", http.MethodGet, "?days=1", true, 503, "run_storage_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewRunStorageHandler(testAuthorizer(tc.auth), t.TempDir())
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(tc.method, RunStoragePath+tc.query, nil))
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if tc.status == 405 && w.Header().Get("Allow") != "GET" {
				t.Fatal("missing read-only Allow header")
			}
			if tc.status == 401 && w.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Fatal("missing authentication challenge")
			}
		})
	}
}

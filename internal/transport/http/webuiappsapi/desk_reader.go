package webuiappsapi

import (
	"net/http"
	"strings"
)

// NewDeskReader exposes the launcher ledger on hosts without a desktop. Use
// the same allowlist for mounting and dispatch: even an accidental wildcard
// mount must never reach a command, application catalog or profile handler.
func NewDeskReader(auth Authorizer, home string) (http.Handler, []string, error) {
	if auth == nil || strings.TrimSpace(home) == "" {
		return nil, nil, ErrInvalidDependencies
	}
	h := &Handler{authorizer: auth, aiHomeDir: home, readOnly: true}
	paths := []string{DeskPath, DeskHistoryPath, DeskAuditPath, DeskInspectPath, CapabilitiesPath}
	mux := http.NewServeMux()
	for _, path := range paths {
		mux.Handle("GET "+path, h)
	}
	return mux, paths, nil
}

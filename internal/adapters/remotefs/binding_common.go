//go:build darwin || linux || windows

package remotefs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

var ErrAuthorityBinding = errors.New("authority binding differs; original private state and journal required")

// Only hashed scope identifiers are stored in the exported root metadata.
// No token, absolute state path or command data is exposed.
func bindingDigest(parts ...string) string {
	raw, _ := json.Marshal(parts)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}
func authorityBinding(root, state, workspace, instance, database, quarantine string) string {
	return "v1:" + bindingDigest(root, state, workspace) + ":" + bindingDigest(instance, database, quarantine)
}
func validBinding(s string) bool {
	parts := strings.Split(s, ":")
	if len(parts) != 3 || parts[0] != "v1" {
		return false
	}
	for _, part := range parts[1:] {
		b, err := hex.DecodeString(part)
		if err != nil || len(b) != 32 || strings.ToLower(part) != part {
			return false
		}
	}
	return true
}
func preflightRootBinding(binding, root, state, workspace, dbPath string) error {
	if !validBinding(binding) || !strings.HasPrefix(binding, "v1:"+bindingDigest(root, state, workspace)+":") {
		return ErrAuthorityBinding
	}
	info, err := os.Lstat(dbPath)
	if err != nil || !info.Mode().IsRegular() {
		return ErrAuthorityBinding
	}
	q, err := os.Lstat(filepath.Join(filepath.Dir(dbPath), "namespace-retained"))
	if err != nil || !q.IsDir() {
		return ErrAuthorityBinding
	}
	return nil
}

package proxyregion

import (
	"encoding/base64"
	"errors"
	"strings"
)

// IDSelector is the durable selector for an ID from the authoritative catalog.
// Historical IDs can look exactly like a display name or region. Tag those at
// selection time; a removed node must not become a query for a different one.
func IDSelector(id string) string {
	if id == "" || id == "auto" || id == "pool" || strings.HasPrefix(id, "node_") || strings.HasPrefix(id, "ssh:") {
		return id
	}
	return "id:" + base64.RawURLEncoding.EncodeToString([]byte(id))
}

// PinnedID recognizes only explicit identities, never display names. The
// management API always receives the original ID, not the selector syntax.
func PinnedID(selector string) (string, bool, error) {
	if strings.HasPrefix(selector, "node_") || strings.HasPrefix(selector, "ssh:") {
		return selector, true, nil
	}
	encoded, tagged := strings.CutPrefix(selector, "id:")
	if !tagged {
		return "", false, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	id := string(raw)
	if err != nil || id == "" || strings.TrimSpace(id) != id || strings.ContainsAny(id, "\r\n\x00") || id == "auto" || id == "pool" {
		return "", true, errors.New("无效的代理节点 ID")
	}
	return id, true, nil
}

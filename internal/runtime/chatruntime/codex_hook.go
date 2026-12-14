package chatruntime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
)

// Codex can reuse run.id for the same hook across turns, and even within
// one resumed turn. Use the original start time shared by both notifications,
// never completion or arrival time. Only the newly mapped hook is modified;
// native evidence, real tool IDs and previously stored cursors stay intact.
func bindCodexHook(mapped *CodexMappedMessage, sessionID, turnID, runID string) {
	if mapped.Type != "timeline.item.started" && mapped.Type != "timeline.item.completed" {
		return
	}
	item := asMap(mapped.Payload["item"])
	detail := asMap(item["detail"])
	started, ok := coerceInt64(item["createdAt"])
	if !ok || started < 0 || mapped.ItemID == "" || item["id"] != mapped.ItemID || detail["callId"] != mapped.ItemID {
		*mapped = codexStreamError("invalid_codex_runtime_notification", nil)
		return
	}
	key, _ := json.Marshal([6]string{sessionID, turnID, runID, mapped.ItemID, asString(detail["name"]), strconv.FormatInt(started, 10)})
	digest := sha256.Sum256(key)
	id := "codex-hook:" + hex.EncodeToString(digest[:])
	mapped.ItemID, item["id"], detail["callId"] = id, id, id
}

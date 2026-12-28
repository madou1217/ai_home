package sessioninventory

import (
	"context"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

// ResolvePaneHarnessNativeID resolves the harness-recorded native session ID for
// one live tmux pane using the exact provenance rules of bindHarnessPanes (tmux
// address, unique session name, or descendant PID from sessions/<pid>.json).
// Ambiguous or absent records return "". Callers own rate limiting and caching.
func ResolvePaneHarnessNativeID(
	ctx context.Context,
	home, hostHome, provider, accountRef, socket, session string,
	panePID int,
) string {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if ctx == nil || ctx.Err() != nil || !publishesHarnessSessions(provider) ||
		panePID <= 0 || strings.TrimSpace(socket) == "" || strings.TrimSpace(session) == "" {
		return ""
	}
	rows := []persistent.SessionRow{{
		Name:       strings.TrimSpace(session),
		Provider:   provider,
		AccountRef: strings.TrimSpace(accountRef),
		Socket:     strings.TrimSpace(socket),
		PanePID:    panePID,
	}}
	inv := &nativeInventory{home: home, hostHome: hostHome}
	index := readHarnessRecords(inv.harnessRecordDirs(rows))
	if len(index.byAddress) == 0 && len(index.byName) == 0 && len(index.byPID) == 0 {
		return ""
	}
	paneOfPID, _ := paneProcessTree(ctx, rows)
	record, found := index.resolve(&rows[0], paneOfPID)
	if !found {
		return ""
	}
	id := strings.TrimSpace(record.SessionID)
	// CodeBuddy writes a transient "interactive-<n>" placeholder right after boot
	// before assigning the real UUID session id; never surface the placeholder.
	if strings.HasPrefix(strings.ToLower(id), "interactive-") {
		return ""
	}
	return id
}

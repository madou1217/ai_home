package sessioninventory

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/regularnativefile"
)

// Claude publishes one small record per live CLI process in
// <config>/sessions/<pid>.json: {pid, sessionId, cwd, tmux, name, status}. The
// tmux field is that process's own "session:@window.%pane" address, so it
// identifies the exact terminal. Matching a hook state by project directory
// cannot: several panes routinely share one CWD and none of them is ordered.
const (
	harnessPaneRecordMaxBytes = 64 << 10
	harnessPaneRecordMaxFiles = 512
)

var (
	harnessSessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,199}$`)
	harnessTmuxAddress      = regexp.MustCompile(`^([^:]+):(@[0-9]+)\.(%[0-9]+)$`)
)

type harnessPaneRecord struct {
	Provider   string
	SessionID  string
	Session    string // tmux session name
	WindowPane string // "@window.%pane"
}

// Two indexes: the full address proves identity for a probed live pane, and
// the session name covers the history collector, which lists tmux sessions
// without a pane probe. Names carry a per-launch stamp, so a name is unique
// among live panes; a duplicate name disqualifies itself instead of guessing.
type harnessPaneIndex struct {
	byAddress map[string]harnessPaneRecord
	byName    map[string]harnessPaneRecord
	conflict  map[string]bool
}

// bindHarnessPanes replaces a guessed or historical native id with the identity
// the harness itself recorded for this terminal. It only touches panes whose
// live tmux address is present in the record, and a mismatching previous id is
// cleared together with the label that was resolved from it.
func (inv *nativeInventory) bindHarnessPanes(
	ctx context.Context,
	rows []persistent.SessionRow,
	onBind func(persistent.SessionRow),
) {
	if len(rows) == 0 || ctx.Err() != nil {
		return
	}
	index := readHarnessPaneRecords(inv.hostHome)
	if len(index.byName) == 0 && len(index.byAddress) == 0 {
		return
	}
	var changed []persistent.SessionRow
	for rowIndex := range rows {
		if ctx.Err() != nil {
			return
		}
		row := &rows[rowIndex]
		if !strings.EqualFold(strings.TrimSpace(row.Provider), "claude") {
			continue
		}
		name := strings.TrimSpace(row.Name)
		if name == "" {
			continue
		}
		record, found := harnessPaneRecord{}, false
		if row.Pane != nil {
			if address := row.Pane.TmuxWindowPane(); address != "" {
				record, found = index.byAddress[name+"\x00"+address]
			}
		}
		if !found {
			record, found = index.byName[name]
		}
		if !found {
			continue
		}
		if strings.TrimSpace(row.NativeID) == record.SessionID {
			continue
		}
		// The previous label was resolved from the previous id, not from this
		// session; keep the pane name and screen, drop the borrowed title.
		row.NativeID, row.Label = record.SessionID, ""
		changed = append(changed, *row)
	}
	if onBind == nil {
		return
	}
	for _, row := range changed {
		onBind(row)
	}
}

// The record schema is Claude Code's own runtime state, not an AIH contract.
// Treat it as best-effort read-only evidence: skip malformed, oversized and
// unrelated files instead of failing the inventory.
func readHarnessPaneRecords(hostHome string) harnessPaneIndex {
	index := harnessPaneIndex{
		byAddress: make(map[string]harnessPaneRecord),
		byName:    make(map[string]harnessPaneRecord),
		conflict:  make(map[string]bool),
	}
	home := strings.TrimSpace(hostHome)
	if home == "" {
		return index
	}
	dir := filepath.Join(home, filepath.FromSlash(providerroot.ConfigDir("claude")), "sessions")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return index
	}
	for fileIndex, entry := range entries {
		if fileIndex >= harnessPaneRecordMaxFiles {
			break
		}
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, readErr := regularnativefile.ReadLimited(filepath.Join(dir, entry.Name()), harnessPaneRecordMaxBytes)
		if readErr != nil {
			continue
		}
		var document struct {
			PID       int    `json:"pid"`
			SessionID string `json:"sessionId"`
			TMUX      string `json:"tmux"`
		}
		if json.Unmarshal(raw, &document) != nil || document.PID <= 0 {
			continue
		}
		sessionID := strings.TrimSpace(document.SessionID)
		if !harnessSessionIDPattern.MatchString(sessionID) {
			continue
		}
		match := harnessTmuxAddress.FindStringSubmatch(strings.TrimSpace(document.TMUX))
		if match == nil {
			continue
		}
		record := harnessPaneRecord{
			Provider:   "claude",
			SessionID:  sessionID,
			Session:    match[1],
			WindowPane: match[2] + "." + match[3],
		}
		index.byAddress[record.Session+"\x00"+record.WindowPane] = record
		if previous, exists := index.byName[record.Session]; exists && previous.SessionID != record.SessionID {
			index.conflict[record.Session] = true
		}
		index.byName[record.Session] = record
	}
	for name := range index.conflict {
		delete(index.byName, name)
	}
	return index
}

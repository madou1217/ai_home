package sessioninventory

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/codebuddyfamily"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/regularnativefile"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// Claude and the CodeBuddy family publish one small record per live CLI process
// in <config>/sessions/<pid>.json. Claude's record also carries the pane's own
// "session:@window.%pane" address; the CodeBuddy record only carries the PID.
//
// Both are the harness's identity for that process, so they bind a pane exactly:
// matching hook states by project directory cannot, because several panes
// routinely share one CWD and none of them is ordered.
const (
	harnessPaneRecordMaxBytes = 64 << 10
	harnessPaneRecordMaxFiles = 512
)

var (
	harnessSessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,199}$`)
	harnessTmuxAddress      = regexp.MustCompile(`^([^:]+):(@[0-9]+)\.(%[0-9]+)$`)
)

type harnessSessionRecord struct {
	Provider    string
	SessionID   string
	EndpointURL string
	Session     string // tmux session name, empty when the harness did not report one
	WindowPane  string // "@window.%pane", empty when unknown
}

// Two indexes: the full tmux address proves identity for a probed live pane,
// and the session name covers the history collector, which lists tmux sessions
// without a pane probe. Names carry a per-launch stamp, so a name is unique
// among live panes; a duplicate name disqualifies itself instead of guessing.
// Records carrying only a PID are matched through the pane's process tree.
type harnessRecordIndex struct {
	byAddress    map[string]harnessSessionRecord
	byName       map[string]harnessSessionRecord
	nameConflict map[string]bool
	byPID        map[int]harnessSessionRecord
	pidConflict  map[int]bool
}

type harnessRecordDir struct {
	provider string
	path     string
}

// bindHarnessPanes replaces a guessed or historical native id with the identity
// the harness itself recorded for this terminal. A mismatching previous id is
// cleared together with the label that was resolved from it.
func (inv *nativeInventory) bindHarnessPanes(
	ctx context.Context,
	rows []persistent.SessionRow,
	paneOfPID map[int]int,
	onBind func(persistent.SessionRow),
) {
	if len(rows) == 0 || ctx.Err() != nil {
		return
	}
	index := readHarnessRecords(inv.harnessRecordDirs(rows))
	if len(index.byAddress) == 0 && len(index.byName) == 0 && len(index.byPID) == 0 {
		return
	}
	matched := make([]harnessSessionRecord, len(rows))
	hasMatch := make([]bool, len(rows))
	for rowIndex := range rows {
		if ctx.Err() != nil {
			return
		}
		record, found := index.resolve(&rows[rowIndex], paneOfPID)
		if !found {
			continue
		}
		matched[rowIndex] = record
		hasMatch[rowIndex] = true
	}
	liveIDs := make([]string, len(rows))
	forRows(ctx, len(rows), func(rowIndex int) {
		if !hasMatch[rowIndex] || matched[rowIndex].EndpointURL == "" {
			return
		}
		probeCtx, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
		liveIDs[rowIndex] = FetchHarnessLiveSessionID(probeCtx, matched[rowIndex].EndpointURL)
		cancel()
	})
	if ctx.Err() != nil {
		return
	}
	var changed []persistent.SessionRow
	for rowIndex := range rows {
		if !hasMatch[rowIndex] {
			continue
		}
		row := &rows[rowIndex]
		record := matched[rowIndex]
		resolvedID := liveIDs[rowIndex]
		if resolvedID == "" {
			// CodeBuddy's sessions/<pid>.json sessionId is one-shot and does not
			// track /clear, /new, or /resume; only use it when no id is bound yet.
			if codebuddyfamilystorage.IsFamilyProvider(record.Provider) {
				if strings.TrimSpace(row.NativeID) == "" {
					resolvedID = record.SessionID
				}
			} else {
				resolvedID = record.SessionID
			}
		}
		if resolvedID == "" || strings.TrimSpace(row.NativeID) == resolvedID {
			continue
		}
		// The previous label was resolved from the previous id, not from this
		// session; keep the pane name and screen, drop the borrowed title.
		row.NativeID, row.Label = resolvedID, ""
		changed = append(changed, *row)
	}
	if onBind == nil {
		return
	}
	for _, row := range changed {
		onBind(row)
	}
}

func (index harnessRecordIndex) resolve(row *persistent.SessionRow, paneOfPID map[int]int) (harnessSessionRecord, bool) {
	provider := strings.ToLower(strings.TrimSpace(row.Provider))
	name := strings.TrimSpace(row.Name)
	if name != "" {
		if row.Pane != nil {
			if address := row.Pane.TmuxWindowPane(); address != "" {
				if record, found := index.byAddress[name+"\x00"+address]; found {
					return record, true
				}
			}
		}
		if record, found := index.byName[name]; found {
			return record, true
		}
	}
	// CodeBuddy records have no tmux address, so the PID is the identity.
	if record, found := index.byPID[index.paneProviderPID(row, provider, paneOfPID)]; found {
		return record, true
	}
	return harnessSessionRecord{}, false
}

// paneProviderPID returns the record PID that belongs to this pane. The pane's
// own PID is the launcher, so only a descendant qualifies.
func (index harnessRecordIndex) paneProviderPID(
	row *persistent.SessionRow,
	provider string,
	paneOfPID map[int]int,
) int {
	if row.PanePID <= 0 || len(paneOfPID) == 0 {
		return 0
	}
	for pid, record := range index.byPID {
		sameProvider := record.Provider == provider ||
			(codebuddyfamilystorage.IsFamilyProvider(record.Provider) && codebuddyfamilystorage.IsFamilyProvider(provider))
		if !sameProvider || paneOfPID[pid] != row.PanePID {
			continue
		}
		return pid
	}
	return 0
}

// Only the providers that actually have a live pane in this inventory are
// read, and only from the host config root plus that account's projection.
func (inv *nativeInventory) harnessRecordDirs(rows []persistent.SessionRow) []harnessRecordDir {
	dirs := make([]harnessRecordDir, 0, 4)
	seen := make(map[string]bool)
	add := func(provider, root string) {
		config := providerroot.ConfigDir(provider)
		if strings.TrimSpace(root) == "" || config == "" {
			return
		}
		path := filepath.Join(root, filepath.FromSlash(config), "sessions")
		key := provider + "\x00" + path
		if seen[key] {
			return
		}
		seen[key] = true
		dirs = append(dirs, harnessRecordDir{provider: provider, path: path})
	}
	for _, row := range rows {
		provider := strings.ToLower(strings.TrimSpace(row.Provider))
		if strings.TrimSpace(row.Socket) == "" || !publishesHarnessSessions(provider) {
			continue
		}
		if inv.hostHome != "" {
			add(provider, inv.hostHome)
		}
		for _, ref := range []string{row.LaunchAccountRef, row.AccountRef} {
			if trimmed := strings.TrimSpace(ref); trimmed != "" {
				if root := sessionread.ResolveAccountRuntimeDir(inv.home, provider, trimmed); root != "" {
					add(provider, root)
				}
			}
		}
	}
	return dirs
}

func publishesHarnessSessions(provider string) bool {
	return provider == "claude" || codebuddyfamilystorage.IsFamilyProvider(provider)
}

// The record schema is each harness's own runtime state, not an AIH contract.
// Treat it as best-effort read-only evidence: skip malformed, oversized and
// unrelated files instead of failing the inventory.
func readHarnessRecords(dirs []harnessRecordDir) harnessRecordIndex {
	index := harnessRecordIndex{
		byAddress:    make(map[string]harnessSessionRecord),
		byName:       make(map[string]harnessSessionRecord),
		nameConflict: make(map[string]bool),
		byPID:        make(map[int]harnessSessionRecord),
		pidConflict:  make(map[int]bool),
	}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir.path)
		if err != nil {
			continue
		}
		for fileIndex, entry := range entries {
			if fileIndex >= harnessPaneRecordMaxFiles {
				break
			}
			if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") || strings.HasPrefix(entry.Name(), "manual-") {
				continue
			}
			raw, readErr := regularnativefile.ReadLimited(filepath.Join(dir.path, entry.Name()), harnessPaneRecordMaxBytes)
			if readErr != nil {
				continue
			}
			var document struct {
				PID       int    `json:"pid"`
				SessionID string `json:"sessionId"`
				URL       string `json:"url"`
				Endpoint  string `json:"endpoint"`
				TMUX      string `json:"tmux"`
			}
			if json.Unmarshal(raw, &document) != nil || document.PID <= 0 {
				continue
			}
			sessionID := strings.TrimSpace(document.SessionID)
			if !harnessSessionIDPattern.MatchString(sessionID) || strings.HasPrefix(strings.ToLower(sessionID), "interactive-") {
				sessionID = ""
			}
			endpointURL := strings.TrimSpace(document.URL)
			if endpointURL == "" {
				endpointURL = strings.TrimSpace(document.Endpoint)
			}
			if sessionID == "" && endpointURL == "" {
				continue
			}
			record := harnessSessionRecord{Provider: dir.provider, SessionID: sessionID, EndpointURL: endpointURL}
			if match := harnessTmuxAddress.FindStringSubmatch(strings.TrimSpace(document.TMUX)); match != nil {
				record.Session, record.WindowPane = match[1], match[2]+"."+match[3]
			}
			index.add(record, document.PID)
		}
	}
	return index.pruneConflicts()
}

func (index harnessRecordIndex) add(record harnessSessionRecord, pid int) {
	if record.Session != "" && record.WindowPane != "" {
		index.byAddress[record.Session+"\x00"+record.WindowPane] = record
	}
	if record.Session != "" {
		if previous, exists := index.byName[record.Session]; exists && previous.SessionID != record.SessionID {
			index.nameConflict[record.Session] = true
		}
		index.byName[record.Session] = record
	}
	if previous, exists := index.byPID[pid]; exists {
		if previous.SessionID != "" && record.SessionID != "" && previous.SessionID != record.SessionID {
			index.pidConflict[pid] = true
		}
		if previous.EndpointURL != "" && record.EndpointURL != "" && previous.EndpointURL != record.EndpointURL {
			index.pidConflict[pid] = true
		}
		if record.SessionID == "" {
			record.SessionID = previous.SessionID
		}
		if record.EndpointURL == "" {
			record.EndpointURL = previous.EndpointURL
		}
	}
	index.byPID[pid] = record
}

func (index harnessRecordIndex) pruneConflicts() harnessRecordIndex {
	for name := range index.nameConflict {
		delete(index.byName, name)
	}
	for pid := range index.pidConflict {
		delete(index.byPID, pid)
	}
	return index
}

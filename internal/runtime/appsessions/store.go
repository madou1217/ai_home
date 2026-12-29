package appsessions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appguard"
	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
)

const (
	storeVersion = 1
	// maxEntries bounds the on-disk history; a desk keeps recent launches only.
	maxEntries = 200
	// exitedRetention keeps exited rows visible for a day so users can see what
	// just closed without accumulating a permanent process graveyard.
	exitedRetention = 24 * time.Hour
)

// ErrNotFound is returned when an instance id no longer exists.
var ErrNotFound = errors.New("app_instance_not_found")

// Store persists launch records under <AIH_HOME>/run/app-instances.json.
type Store struct {
	path string
	mu   sync.Mutex
}

type storeDocument struct {
	Version   int        `json:"version"`
	Instances []Instance `json:"instances"`
}

// New returns a store rooted at the supplied AIH home.
func New(aiHomeDir string) *Store {
	home := strings.TrimSpace(aiHomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
		home = filepath.Join(home, ".ai_home")
	}
	return &Store{path: filepath.Join(home, "run", "app-instances.json")}
}

// Path returns the backing file (for diagnostics).
func (store *Store) homeDir() string {
	if store == nil || store.path == "" {
		return ""
	}
	return filepath.Dir(filepath.Dir(store.path))
}

func (store *Store) Path() string {
	if store == nil {
		return ""
	}
	return store.path
}

// Add appends one launch record and resolves its process immediately.
func (store *Store) Add(ctx context.Context, instance Instance) (Instance, error) {
	if store == nil {
		return Instance{}, errors.New("app_sessions_store_unavailable")
	}
	if instance.ID == "" {
		instance.ID = randomID()
	}
	// Pin a launcher-owned PID before waiting behind another writer.
	if instance.Manual {
		instance.PIDStarts = pinProcesses(instance.PIDs)
		for pid, stamp := range instance.PIDStarts {
			if time.UnixMicro(stamp).UnixMilli() > instance.StartedAtMs {
				delete(instance.PIDStarts, pid)
			}
		}
	}
	instance.ProxyStart = processStamp(instance.ProxyPID)
	instance.GuardStart = processStamp(instance.GuardPID)
	store.mu.Lock()
	defer store.mu.Unlock()
	release, err := store.lockDocument()
	if err != nil {
		return Instance{}, err
	}
	defer release()
	document, err := store.loadLocked()
	if err != nil {
		return Instance{}, err
	}
	// Refresh before deduplicating: a repeated Chromium launch with the same
	// proxy URL reuses one profile, and Chrome hands the new window to that
	// existing process. Appending another record would make the desk show the
	// same live PID two or three times.
	now := time.Now()
	refreshTracked(document.Instances, now, make(map[int]struct{}))
	if instance.ProfileDir != "" {
		for index := range document.Instances {
			existing := &document.Instances[index]
			if existing.ProfileDir != instance.ProfileDir || existing.Manual != instance.Manual || !existing.ActiveNow() {
				continue
			}
			if instance.Manual {
				// A previous confirmation must not acquire authority over a new launch.
				if existing.pending || !samePIDs(existing.PIDs, instance.PIDs) || !maps.Equal(existing.PIDStarts, instance.PIDStarts) {
					continue
				}
			} else if existing.pending || (len(existing.PIDStarts) == 0 && existing.Status != StatusStarting) {
				continue
			}
			existing.Proxied = instance.Proxied
			existing.ProxyURL = instance.ProxyURL
			existing.ProxyMode = instance.ProxyMode
			existing.ProxySelector = instance.ProxySelector
			existing.ProxyPID, existing.ProxyStart = instance.ProxyPID, instance.ProxyStart
			existing.ProxyCountry = instance.ProxyCountry
			existing.ProxyCity = instance.ProxyCity
			existing.ProxyRegion = instance.ProxyRegion
			if instance.GuardError != "" && !existing.GuardActive {
				existing.GuardError = instance.GuardError
			}
			instance.ID = existing.ID
			break
		}
	}
	if !hasInstance(document, instance.ID) {
		document.Instances = append(document.Instances, instance)
	}
	if _, err := store.refresh(ctx, document, now, !instance.Manual); err != nil {
		return Instance{}, err
	}
	document.Instances = prune(document.Instances, now)
	if err := store.saveLocked(document); err != nil {
		return Instance{}, err
	}
	for _, current := range document.Instances {
		if current.ID == instance.ID {
			return current, nil
		}
	}
	return instance, nil
}

func hasInstance(document *storeDocument, id string) bool {
	for _, row := range document.Instances {
		if row.ID == id {
			return true
		}
	}
	return false
}

// List refreshes process state and returns instances newest-first.
func (store *Store) List(ctx context.Context) ([]Instance, error) {
	if store == nil {
		return nil, errors.New("app_sessions_store_unavailable")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	release, err := store.lockDocument()
	if err != nil {
		return nil, err
	}
	defer release()
	document, err := store.loadLocked()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	changed, err := store.refresh(ctx, document, now, true)
	if err != nil {
		return nil, err
	}
	if store.reapProxyEntriesLocked(ctx, document, now) {
		changed = true
	}
	before := len(document.Instances)
	document.Instances = prune(document.Instances, now)
	if changed || before != len(document.Instances) {
		if err := store.saveLocked(document); err != nil {
			return nil, err
		}
	}
	return newestFirst(document), nil
}

func newestFirst(document *storeDocument) []Instance {
	result := append([]Instance(nil), document.Instances...)
	for i := range result {
		if result[i].pending {
			result[i].Live = false
			result[i].Status = StatusUnknown
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		return result[i].StartedAtMs > result[j].StartedAtMs
	})
	return result
}

// Kill terminates the selected instances (or every live instance when ids is empty).
func (store *Store) Kill(ctx context.Context, ids []string) ([]KillResult, error) {
	if store == nil {
		return nil, errors.New("app_sessions_store_unavailable")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	release, lockErr := store.lockDocument()
	if lockErr != nil {
		return nil, lockErr
	}
	defer release()
	document, err := store.loadLocked()
	if err != nil {
		return nil, err
	}
	if _, err := store.refresh(ctx, document, time.Now(), true); err != nil {
		return nil, err
	}
	selected := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			selected[trimmed] = struct{}{}
		}
	}
	var processes []Process
	if needsProcessList(document) {
		processes, err = listProcesses(ctx)
		if err != nil {
			return nil, err
		}
	}
	var results []KillResult
	now := time.Now()
	guardPIDs := make(map[int]Instance)
	for index := range document.Instances {
		instance := &document.Instances[index]
		if len(selected) > 0 {
			if _, wanted := selected[instance.ID]; !wanted {
				continue
			}
		} else if !instance.ActiveNow() {
			continue
		}
		if instance.pending {
			results = append(results, KillResult{ID: instance.ID, Name: instance.Name, Message: "进程身份尚未核实"})
			continue
		}
		pids := killTargets(*instance, processes)
		if len(pids) == 0 {
			results = append(results, KillResult{ID: instance.ID, Name: instance.Name, Message: "进程已退出"})
			continue
		}
		signalled, killErr := terminateProcesses(ctx, pids)
		if killErr != nil {
			results = append(results, KillResult{ID: instance.ID, Name: instance.Name, PIDs: signalled, Message: killErr.Error()})
			continue
		}
		if len(signalled) == 0 {
			results = append(results, KillResult{ID: instance.ID, Name: instance.Name, Message: "进程已退出或身份已变更"})
			continue
		}
		instance.PIDStarts, instance.ExitObserved = nil, false
		instance.Live = false
		instance.Status = StatusExited
		instance.ExitedAtMs = now.UnixMilli()
		instance.PIDs = nil
		if instance.GuardPID > 0 {
			guardPIDs[instance.GuardPID] = *instance
			instance.GuardPID, instance.GuardStart = 0, 0
			instance.GuardActive = false
		}
		results = append(results, KillResult{ID: instance.ID, Name: instance.Name, PIDs: signalled, Killed: true})
	}
	killed := make(map[string]*KillResult)
	for i := range results {
		if results[i].Killed {
			killed[results[i].ID] = &results[i]
		}
	}
	if len(killed) > 0 {
		store.reapListeners(ctx, document.Instances, now, killed)
	}
	for pid, row := range guardPIDs {
		if guardPIDReferenced(document.Instances, pid) || !sameGeneration(pid, row.GuardStart) {
			continue
		}
		appguard.StopInstance(store.homeDir(), row.ID, pid)
	}
	if err := store.saveLocked(document); err != nil {
		return results, err
	}
	return results, nil
}

func guardPIDReferenced(instances []Instance, pid int) bool {
	if pid <= 0 {
		return false
	}
	for _, instance := range instances {
		if instance.ActiveNow() && instance.GuardPID == pid {
			return true
		}
	}
	return false
}

// ReplaceProxyEntries commits a shared listener change in one locked write.
// A parallel kill, restart or newer renewal must not be overwritten. No proxy
// can be reaped between the first and last consumers of the same generation.
func (store *Store) ReplaceProxyEntries(previous []Instance, entry ProxyEntry) (map[string]bool, error) {
	if store == nil || len(previous) == 0 {
		return nil, ErrNotFound
	}
	before := make(map[string]Instance, len(previous))
	for _, old := range previous {
		before[old.ID] = old
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	release, err := store.lockDocument()
	if err != nil {
		return nil, err
	}
	defer release()
	document, err := store.loadLocked()
	if err != nil {
		return nil, err
	}
	stamp := processStamp(entry.PID)
	if stamp == 0 || entry.PID == os.Getpid() {
		return nil, errors.New("无法核实临时代理进程")
	}
	updated := make(map[string]bool, len(previous))
	for index := range document.Instances {
		instance := &document.Instances[index]
		old, ok := before[instance.ID]
		if !ok || !instance.ActiveNow() || !instance.Proxied || instance.ProxyURL != old.ProxyURL || instance.ProxySelector != old.ProxySelector || instance.ProxyPID != old.ProxyPID || instance.ProxyStart != old.ProxyStart {
			continue
		}
		instance.ProxyURL = entry.URL
		instance.ProxySelector = strings.TrimSpace(entry.Selector)
		instance.ProxyCountry = proxyregion.NormalizeCountry(entry.Country)
		instance.ProxyCity = strings.ToUpper(strings.TrimSpace(entry.City))
		instance.ProxyRegion = strings.TrimSpace(entry.Region)
		instance.ProxyPID, instance.ProxyStart = entry.PID, stamp
		instance.ProxyHealth, instance.ProxyHealthDetail, instance.EgressIP = "", "", ""
		updated[instance.ID] = true
	}
	if len(updated) == 0 {
		return nil, ErrNotFound
	}
	return updated, store.saveLocked(document)
}

// MarkExited marks a manual Provider row as ended.
func (store *Store) MarkExited(id string) error {
	if store == nil {
		return errors.New("app_sessions_store_unavailable")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrNotFound
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	release, lockErr := store.lockDocument()
	if lockErr != nil {
		return lockErr
	}
	defer release()
	document, err := store.loadLocked()
	if err != nil {
		return err
	}
	for index := range document.Instances {
		instance := &document.Instances[index]
		if instance.ID != id {
			continue
		}
		instance.PIDStarts, instance.ExitObserved = nil, false
		instance.Live = false
		instance.Status = StatusExited
		instance.ExitedAtMs = time.Now().UnixMilli()
		return store.saveLocked(document)
	}
	return ErrNotFound
}

// MarkExitedByProfile ends manual rows for a launcher-owned profile key.
func (store *Store) MarkExitedByProfile(profileDir string) error {
	profileDir = strings.TrimSpace(profileDir)
	if store == nil || profileDir == "" {
		return nil
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	release, lockErr := store.lockDocument()
	if lockErr != nil {
		return lockErr
	}
	defer release()
	document, err := store.loadLocked()
	if err != nil {
		return err
	}
	changed := false
	now := time.Now().UnixMilli()
	for index := range document.Instances {
		instance := &document.Instances[index]
		if instance.ProfileDir != profileDir || !instance.ActiveNow() {
			continue
		}
		instance.PIDStarts, instance.ExitObserved = nil, false
		instance.Live = false
		instance.Status = StatusExited
		instance.ExitedAtMs = now
		changed = true
	}
	if !changed {
		return nil
	}
	return store.saveLocked(document)
}

// RoutePatch updates the resolved launch/egress route facts for a CLI instance.
type RoutePatch struct {
	AccountRef  string
	LaunchMode  string
	EgressMode  string
	EgressLabel string
	RelayURL    string
	ProxyURL    string
}

// UpdateRoute persists truthful CLI egress metadata so App Desk never falls back
// to labeling unknown or relayed sessions as direct.
func (store *Store) UpdateRoute(id string, patch RoutePatch) error {
	if store == nil {
		return errors.New("app_sessions_store_unavailable")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrNotFound
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	release, lockErr := store.lockDocument()
	if lockErr != nil {
		return lockErr
	}
	defer release()
	document, err := store.loadLocked()
	if err != nil {
		return err
	}
	for index := range document.Instances {
		instance := &document.Instances[index]
		if instance.ID != id {
			continue
		}
		if v := strings.TrimSpace(patch.AccountRef); v != "" {
			instance.AccountRef = v
		}
		if v := strings.TrimSpace(patch.LaunchMode); v != "" {
			instance.LaunchMode = v
		}
		if v := strings.TrimSpace(patch.EgressMode); v != "" {
			instance.EgressMode = v
		}
		if v := strings.TrimSpace(patch.EgressLabel); v != "" {
			instance.EgressLabel = v
		}
		if v := strings.TrimSpace(patch.RelayURL); v != "" {
			instance.RelayURL = v
		}
		if v := strings.TrimSpace(patch.ProxyURL); v != "" {
			instance.Proxied = true
			instance.ProxyURL = v
		}
		return store.saveLocked(document)
	}
	return ErrNotFound
}

// SetGuard records the NetGuard process attached to an instance.
func (store *Store) SetGuard(id string, pid int, backend, errorText string) error {
	if store == nil {
		return errors.New("app_sessions_store_unavailable")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrNotFound
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	release, lockErr := store.lockDocument()
	if lockErr != nil {
		return lockErr
	}
	defer release()
	document, err := store.loadLocked()
	if err != nil {
		return err
	}
	for index := range document.Instances {
		instance := &document.Instances[index]
		if instance.ID != id {
			continue
		}
		instance.GuardPID = pid
		instance.GuardStart = processStamp(pid)
		instance.GuardBackend = strings.TrimSpace(backend)
		instance.GuardActive = pid > 0
		instance.GuardError = strings.TrimSpace(errorText)
		return store.saveLocked(document)
	}
	return ErrNotFound
}

// History refreshes state and returns exited rows newest-first.
//
// The live desk only shows ActiveNow rows; this is the explicit history view
// so ended launches do not accumulate in the running list.
func (store *Store) History(ctx context.Context) ([]Instance, error) {
	instances, err := store.List(ctx)
	if err != nil {
		return nil, err
	}
	_, history := SplitActive(instances)
	return history, nil
}

// RemoveHistory deletes exited records without touching processes (use Kill to
// stop live ones). Live rows are always kept; empty ids clears all history.
func (store *Store) RemoveHistory(ctx context.Context, ids []string) (int, error) {
	if store == nil {
		return 0, errors.New("app_sessions_store_unavailable")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	release, lockErr := store.lockDocument()
	if lockErr != nil {
		return 0, lockErr
	}
	defer release()
	document, err := store.loadLocked()
	if err != nil {
		return 0, err
	}
	if _, refreshErr := store.refresh(ctx, document, time.Now(), true); refreshErr != nil {
		return 0, refreshErr
	}
	selected := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			selected[trimmed] = struct{}{}
		}
	}
	kept := document.Instances[:0]
	removed := 0
	for _, instance := range document.Instances {
		if !instance.removable() {
			kept = append(kept, instance)
			continue
		}
		if len(selected) > 0 {
			if _, drop := selected[instance.ID]; !drop {
				kept = append(kept, instance)
				continue
			}
		}
		removed++
	}
	document.Instances = kept
	if removed == 0 {
		return 0, nil
	}
	if err := store.saveLocked(document); err != nil {
		return 0, err
	}
	return removed, nil
}

// reapProxyEntriesLocked stops temporary proxy entries whose last app instance
// has exited naturally. Explicit Kill does this immediately; this covers the
// user closing the app window themselves, without leaving a serve child behind.
func (store *Store) reapProxyEntriesLocked(ctx context.Context, document *storeDocument, now time.Time) bool {
	changed := store.reapListeners(ctx, document.Instances, now, nil)
	guards := make(map[int]struct{})
	for _, row := range document.Instances {
		if row.ActiveNow() && row.GuardPID > 0 {
			guards[row.GuardPID] = struct{}{}
		}
	}
	for index := range document.Instances {
		instance := &document.Instances[index]
		if instance.GuardPID <= 0 || instance.ActiveNow() {
			continue
		}
		if _, used := guards[instance.GuardPID]; used {
			continue
		}
		if instance.ExitedAtMs > 0 && now.Sub(time.UnixMilli(instance.ExitedAtMs)) < 3*time.Second {
			continue
		}
		if sameGeneration(instance.GuardPID, instance.GuardStart) {
			appguard.StopInstance(store.homeDir(), instance.ID, instance.GuardPID)
		}
		instance.GuardPID, instance.GuardStart = 0, 0
		instance.GuardActive = false
		changed = true
	}
	return changed
}

func (store *Store) loadLocked() (*storeDocument, error) {
	document := &storeDocument{Version: storeVersion}
	raw, err := os.ReadFile(store.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return document, nil
		}
		return nil, err
	}
	if json.Unmarshal(raw, document) != nil || document.Version != storeVersion {
		// A stale/corrupt desk must not block launches; start a new document.
		return &storeDocument{Version: storeVersion}, nil
	}
	return document, nil
}

func (store *Store) saveLocked(document *storeDocument) error {
	directory := filepath.Dir(store.path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(document)
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(directory, ".app-instances-*.json")
	if err != nil {
		return err
	}
	name := temporary.Name()
	if _, err := temporary.Write(raw); err != nil {
		_ = temporary.Close()
		_ = os.Remove(name)
		return err
	}
	if err := temporary.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	_ = os.Chmod(name, 0o600)
	if err := os.Rename(name, store.path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

func (row Instance) removable() bool {
	return !row.ActiveNow() && row.GuardPID <= 0 && row.ProxyPID <= 0
}

func prune(instances []Instance, now time.Time) []Instance {
	cutoff := now.Add(-exitedRetention).UnixMilli()
	kept := make([]Instance, 0, len(instances))
	for _, instance := range instances {
		if instance.removable() && instance.ExitedAtMs > 0 && instance.ExitedAtMs < cutoff {
			continue
		}
		kept = append(kept, instance)
	}
	// Bound history, never discard an older running application to keep a
	// more recent exit record.
	if excess := len(kept) - maxEntries; excess > 0 {
		trimmed := kept[:0]
		for _, row := range kept {
			if excess > 0 && row.removable() {
				excess--
				continue
			}
			trimmed = append(trimmed, row)
		}
		kept = trimmed
	}
	return kept
}

func samePIDs(left, right []int) bool {
	if len(left) != len(right) {
		return false
	}
	seen := make(map[int]struct{}, len(left))
	for _, pid := range left {
		seen[pid] = struct{}{}
	}
	for _, pid := range right {
		if _, ok := seen[pid]; !ok {
			return false
		}
	}
	return true
}

func randomID() string {
	buffer := make([]byte, 8)
	if _, err := rand.Read(buffer); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format("150405.000000000")))
	}
	return hex.EncodeToString(buffer)
}

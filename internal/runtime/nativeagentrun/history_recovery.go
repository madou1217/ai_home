package nativeagentrun

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/core/usageledger"
)

const historyRecoveryDirectory = "native-agent-history-recovery"
const historyRecoveryLimit = 8

var ErrHistoryRecoveryBusy = errors.New("native_history_recovery_busy")
var ErrHistoryRecoveryLimit = errors.New("native_history_recovery_limit")

type HistoryRecovery struct {
	Previous string                 `json:"previous_index"`
	Active   string                 `json:"active_index"`
	History  usageledger.RunHistory `json:"history"`
}

func recoveryBase(home string) string        { return filepath.Join(home, "run", historyRecoveryDirectory) }
func originalHistoryPath(home string) string { return base(home) + ".history.sqlite" }

func openRecoveryRoot(home string, create bool) (*os.Root, error) {
	if !filepath.IsAbs(home) {
		return nil, ErrInvalid
	}
	path := recoveryBase(home)
	if create {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return nil, ErrInvalid
	}
	return os.OpenRoot(path)
}

func readActiveGeneration(root *os.Root) (string, error) {
	st, err := root.Lstat("active")
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() || st.Size() != 33 {
		return "", ErrInvalid
	}
	f, err := root.Open("active")
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 34))
	if err != nil {
		return "", err
	}
	if len(raw) != 33 || raw[32] != '\n' || !generationPattern.MatchString(string(raw[:32])) {
		return "", ErrInvalid
	}
	return string(raw[:32]), nil
}

func activeHistoryIndexPath(home string) (string, error) {
	root, err := openRecoveryRoot(home, false)
	if errors.Is(err, fs.ErrNotExist) {
		return originalHistoryPath(home), nil
	}
	if err != nil {
		return "", err
	}
	defer root.Close()
	gen, err := readActiveGeneration(root)
	if err != nil {
		return "", err
	}
	if gen == "" {
		return originalHistoryPath(home), nil
	}
	st, err := root.Lstat(gen)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return "", ErrInvalid
	}
	st, err = root.Lstat(filepath.Join(gen, "index.sqlite"))
	if err != nil || !st.Mode().IsRegular() {
		return "", ErrInvalid
	}
	return filepath.Join(recoveryBase(home), gen, "index.sqlite"), nil
}

func validateIndexSidecars(path string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		st, err := os.Lstat(path + suffix)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return ErrInvalid
		}
	}
	return nil
}

// RecoverHistoryIndex is an explicit local maintenance operation. It never
// opens, renames, or overwrites the old database or its sidecars. An independently
// verified private generation is published only after successful rebuild.
// In-flight readers may finish on the old generation; their cursors then expire.
func RecoverHistoryIndex(ctx context.Context, home string) (HistoryRecovery, error) {
	var result HistoryRecovery
	if err := ctx.Err(); err != nil {
		return result, err
	}
	registry, err := open(home, false)
	if err != nil {
		return result, err
	}
	registry.Close()
	root, err := openRecoveryRoot(home, true)
	if err != nil {
		return result, err
	}
	defer root.Close()
	lock, err := openRecoveryLock(root)
	if err != nil {
		return result, err
	}
	defer lock.Close()
	previous, err := readActiveGeneration(root)
	if err != nil {
		return result, err
	}
	result.Previous = originalHistoryPath(home)
	if previous != "" {
		result.Previous = filepath.Join(recoveryBase(home), previous, "index.sqlite")
	}
	// Count all generation directories, including interrupted attempts. Keep
	// recovery evidence bounded; never automatically remove previous files.
	entries, err := root.Open(".")
	if err != nil {
		return result, err
	}
	names, err := entries.ReadDir(historyRecoveryLimit + 4)
	entries.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return result, err
	}
	count := 0
	for _, entry := range names {
		if generationPattern.MatchString(entry.Name()) {
			if !entry.IsDir() {
				return result, ErrInvalid
			}
			count++
		} else if entry.Name() != "active" && entry.Name() != "recover.lock" {
			// An unexpected artifact must not be overwritten or silently ignored.
			return result, ErrInvalid
		}
	}
	if count >= historyRecoveryLimit || len(names) >= historyRecoveryLimit+4 {
		return result, ErrHistoryRecoveryLimit
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return result, err
	}
	gen := hex.EncodeToString(nonce[:])
	if err = root.Mkdir(gen, 0700); err != nil {
		return result, err
	}
	// Only this newly allocated directory is ours to clean on failure.
	stage := filepath.Join(recoveryBase(home), gen)
	published := false
	defer func() {
		if !published {
			_ = root.RemoveAll(gen)
		}
	}()
	path := filepath.Join(stage, "index.sqlite")
	page, err := historyPageAt(ctx, home, "", path)
	if err != nil {
		return result, err
	}
	if page.FirstCursor == "" {
		return result, ErrHistoryChanged
	}
	db, err := openHistoryIndexAt(ctx, path, false, false, 750)
	if err != nil {
		return result, err
	}
	var checked string
	checkErr := db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&checked)
	closeErr := db.Close()
	if checkErr != nil {
		return result, checkErr
	}
	if closeErr != nil {
		return result, closeErr
	}
	if checked != "ok" {
		return result, ErrInvalid
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	// Record ownership before publication; the marker also identifies this
	// generation if its SQLite header is later physically damaged.
	if err = writeRecoveryOwner(root, gen); err != nil {
		return result, err
	}
	current, err := readActiveGeneration(root)
	if err != nil {
		return result, err
	}
	if current != previous {
		return result, ErrHistoryChanged
	}
	f, err := root.OpenFile(filepath.Join(gen, "publish"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return result, err
	}
	_, err = io.WriteString(f, gen+"\n")
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return result, err
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	if err = root.Rename(filepath.Join(gen, "publish"), "active"); err != nil {
		return result, err
	}
	published = true
	result.Active = path
	result.History = page
	return result, nil
}

func openRecoveryLock(root *os.Root) (*os.File, error) { return openHistoryLock(root, false) }

func openHistoryLock(root *os.Root, shared bool) (*os.File, error) {
	st, err := root.Lstat("recover.lock")
	if err == nil && !st.Mode().IsRegular() {
		return nil, ErrInvalid
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	f, err := root.OpenFile("recover.lock", os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	current, err := root.Lstat("recover.lock")
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(current, opened) {
		f.Close()
		return nil, ErrInvalid
	}
	if shared {
		err = tryHistoryReadLock(f)
	} else {
		err = tryRecoveryLock(f)
	}
	if err != nil {
		f.Close()
		return nil, ErrHistoryRecoveryBusy
	}
	return f, nil
}

// The recovery store is separate from the authoritative registry and shared DB.
// The regular storage report describes the currently selected index.
func inspectHistoryIndexes(home string) (active, preserved FileStorage, count int) {
	path, err := activeHistoryIndexPath(home)
	if err != nil {
		active.Incomplete = true
		preserved.Incomplete = true
		return
	}
	active = InspectSQLiteFiles(path)
	root, err := openRecoveryRoot(home, false)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		preserved.Incomplete = true
		return
	}
	defer root.Close()
	add := func(p string) {
		if p == path {
			return
		}
		f := InspectSQLiteFiles(p)
		preserved.Files += f.Files
		preserved.LogicalBytes += f.LogicalBytes
		preserved.Incomplete = preserved.Incomplete || f.Incomplete
	}
	add(originalHistoryPath(home))
	dir, err := root.Open(".")
	if err != nil {
		preserved.Incomplete = true
		return
	}
	defer dir.Close()
	entries, err := dir.ReadDir(historyRecoveryLimit + 3)
	if err != nil && !errors.Is(err, io.EOF) {
		preserved.Incomplete = true
		return
	}
	if len(entries) >= historyRecoveryLimit+3 {
		preserved.Incomplete = true
	}
	for _, entry := range entries {
		if entry.Name() == "active" || entry.Name() == "recover.lock" {
			continue
		}
		if !generationPattern.MatchString(entry.Name()) || !entry.IsDir() {
			preserved.Incomplete = true
			continue
		}
		if count == historyRecoveryLimit {
			preserved.Incomplete = true
			break
		}
		count++
		add(filepath.Join(recoveryBase(home), entry.Name(), "index.sqlite"))
	}
	current, err := activeHistoryIndexPath(home)
	if err != nil || current != path {
		active.Incomplete = true
		preserved.Incomplete = true
	}
	return
}

// Relative paths are used only for human-readable CLI output.
func (r HistoryRecovery) Summary(home string) string {
	previous, _ := filepath.Rel(home, r.Previous)
	active, _ := filepath.Rel(home, r.Active)
	return fmt.Sprintf("Previous index preserved: %s\nActive index: %s\nSkipped receipts: %d; index truncated: %t", strings.TrimSpace(previous), strings.TrimSpace(active), r.History.IndexSkipped, r.History.IndexTruncated)
}

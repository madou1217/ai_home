package nativeagentrun

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
)

const historyOwnerName = "owner"
const historyPruneMaxBytes int64 = 256 * 1024 * 1024

var ErrHistoryPruneChanged = errors.New("native_history_prune_changed")
var ErrHistoryPruneProtected = errors.New("native_history_prune_protected")

type HistoryPruneCandidate struct {
	Generation   string `json:"generation"`
	Status       string `json:"status"`
	Files        int    `json:"files"`
	LogicalBytes int64  `json:"logical_bytes"`
	Confirmation string `json:"confirmation,omitempty"`
}
type HistoryPrunePreview struct {
	Active            string                  `json:"active_generation"`
	OriginalPreserved bool                    `json:"original_preserved"`
	Candidates        []HistoryPruneCandidate `json:"candidates"`
}
type HistoryPruneResult struct {
	Generation   string `json:"generation"`
	RemovedFiles int    `json:"removed_files"`
	LogicalBytes int64  `json:"logical_bytes"`
	Removed      bool   `json:"removed"`
}

func ownerContents(gen string) string { return "aih-native-history-index:v1:" + gen + "\n" }
func writeRecoveryOwner(root *os.Root, gen string) error {
	f, err := root.OpenFile(filepath.Join(gen, historyOwnerName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.WriteString(f, ownerContents(gen))
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}

// Hold the shared OS lock until the caller has closed the database. If the
// recovery directory does not yet exist, pin the original path (never pruned).
func pinHistoryIndex(home string) (string, *os.File, error) {
	root, err := openRecoveryRoot(home, false)
	if errors.Is(err, fs.ErrNotExist) {
		return originalHistoryPath(home), nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	defer root.Close()
	lock, err := openHistoryLock(root, true)
	if err != nil {
		return "", nil, err
	}
	path, err := activeHistoryIndexPath(home)
	if err != nil {
		lock.Close()
		return "", nil, err
	}
	return path, lock, nil
}

type pruneFile struct {
	name string
	info os.FileInfo
}
type pruneSnapshot struct {
	candidate HistoryPruneCandidate
	files     []pruneFile
	dir       os.FileInfo
}

// Validate only positively identified legacy indexes. Immutable mode never
// consults or changes sidecars; legacy directories with sidecars are protected.
func legacyHistoryOwned(ctx context.Context, path string) bool {
	u := sqlitefile.URL(path)
	q := u.Query()
	q.Set("mode", "ro")
	q.Set("immutable", "1")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return false
	}
	defer db.Close()
	var id, n, known int
	if db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&id) != nil || id != historyIndexApplicationID {
		return false
	}
	if db.QueryRowContext(ctx, `SELECT count(*),COALESCE(sum(CASE WHEN
 (type='table' AND name IN ('native_history_entries','native_history_state','native_history_launch_events','native_history_receipt_stamps')) OR
 (type='index' AND name='native_history_order') THEN 1 ELSE 0 END),0)
 FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'`).Scan(&n, &known) != nil || n != 5 || known != 5 {
		return false
	}
	var check string
	return db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&check) == nil && check == "ok"
}

func inspectPruneGeneration(ctx context.Context, root *os.Root, home, active, gen string) (pruneSnapshot, error) {
	s := pruneSnapshot{candidate: HistoryPruneCandidate{Generation: gen, Status: "protected"}}
	c := &s.candidate
	if gen == active {
		c.Status = "active"
		return s, nil
	}
	if err := ctx.Err(); err != nil {
		return s, err
	}
	st, err := root.Lstat(gen)
	if err != nil {
		return s, err
	}
	if !st.IsDir() {
		return s, nil
	}
	s.dir = st
	dir, err := root.Open(gen)
	if err != nil {
		return s, err
	}
	entries, err := dir.ReadDir(7)
	dir.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return s, err
	}
	if len(entries) == 0 || len(entries) >= 7 {
		return s, nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	owned := false
	main := false
	sidecars := false
	h := sha256.New()
	fmt.Fprintf(h, "aih-history-prune:v1\n%s\n%s\n", active, gen)
	for _, entry := range entries {
		if err = ctx.Err(); err != nil {
			return s, err
		}
		name := entry.Name()
		switch name {
		case historyOwnerName, "index.sqlite", "index.sqlite-wal", "index.sqlite-shm", "index.sqlite-journal":
		default:
			return s, nil
		}
		rel := filepath.Join(gen, name)
		info, err := root.Lstat(rel)
		if err != nil {
			return s, err
		}
		if !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > historyPruneMaxBytes-c.LogicalBytes {
			return s, nil
		}
		f, err := root.Open(rel)
		if err != nil {
			return s, err
		}
		opened, err := f.Stat()
		if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
			f.Close()
			return s, ErrHistoryPruneChanged
		}
		fmt.Fprintf(h, "%s\x00%d\x00%d\x00", name, info.Size(), info.ModTime().UnixNano())
		switch name {
		case historyOwnerName:
			raw, e := io.ReadAll(io.LimitReader(f, 128))
			if e != nil {
				f.Close()
				return s, e
			}
			if string(raw) != ownerContents(gen) {
				f.Close()
				return s, nil
			}
			owned = true
			h.Write(raw)
		case "index.sqlite":
			main = true
			var header [100]byte
			n, e := io.ReadFull(f, header[:])
			if e != nil && !errors.Is(e, io.EOF) && !errors.Is(e, io.ErrUnexpectedEOF) {
				f.Close()
				return s, e
			}
			// A recognizable foreign SQLite header remains protected even if a
			// stale ownership marker is present.
			if n >= 72 && string(header[:16]) == "SQLite format 3\x00" && binary.BigEndian.Uint32(header[68:72]) != historyIndexApplicationID {
				f.Close()
				return s, nil
			}
			if _, err = f.Seek(0, io.SeekStart); err != nil {
				f.Close()
				return s, err
			}
			if err = hashPruneFile(ctx, h, f, info.Size()); err != nil {
				f.Close()
				return s, err
			}
		default:
			sidecars = true
			if err = hashPruneFile(ctx, h, f, info.Size()); err != nil {
				f.Close()
				return s, err
			}
		}
		after, err := f.Stat()
		f.Close()
		if err != nil || !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
			return s, ErrHistoryPruneChanged
		}
		s.files = append(s.files, pruneFile{name, info})
		c.Files++
		c.LogicalBytes += info.Size()
	}
	if !owned {
		if !main || sidecars || !legacyHistoryOwned(ctx, filepath.Join(recoveryBase(home), gen, "index.sqlite")) {
			return s, nil
		}
	}
	if err = ctx.Err(); err != nil {
		return s, err
	}
	c.Status = "eligible"
	c.Confirmation = hex.EncodeToString(h.Sum(nil))
	return s, nil
}

func hashPruneFile(ctx context.Context, w io.Writer, r io.Reader, size int64) error {
	buf := make([]byte, 64*1024)
	for size > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.ReadFull(r, buf[:min(int64(len(buf)), size)])
		if err != nil {
			return err
		}
		if _, err = w.Write(buf[:n]); err != nil {
			return err
		}
		size -= int64(n)
	}
	return nil
}

func listPruneGenerations(root *os.Root) ([]string, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(historyRecoveryLimit + 3)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) >= historyRecoveryLimit+3 {
		return nil, ErrHistoryRecoveryLimit
	}
	var gens []string
	for _, e := range entries {
		if e.Name() == "active" || e.Name() == "recover.lock" {
			continue
		}
		if !generationPattern.MatchString(e.Name()) || !e.IsDir() {
			return nil, ErrHistoryPruneProtected
		}
		gens = append(gens, e.Name())
	}
	if len(gens) > historyRecoveryLimit {
		return nil, ErrHistoryRecoveryLimit
	}
	sort.Strings(gens)
	return gens, nil
}

// PreviewHistoryPrune never removes files. The confirmation binds exact
// inactive-generation content to the current active pointer.
func PreviewHistoryPrune(ctx context.Context, home string) (HistoryPrunePreview, error) {
	out := HistoryPrunePreview{OriginalPreserved: true, Candidates: []HistoryPruneCandidate{}}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	root, err := openRecoveryRoot(home, false)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer root.Close()
	lock, err := openHistoryLock(root, true)
	if err != nil {
		return out, err
	}
	defer lock.Close()
	out.Active, err = readActiveGeneration(root)
	if err != nil {
		return out, err
	}
	if _, err = activeHistoryIndexPath(home); err != nil {
		return out, err
	}
	gens, err := listPruneGenerations(root)
	if err != nil {
		return out, err
	}
	for _, gen := range gens {
		snapshot, err := inspectPruneGeneration(ctx, root, home, out.Active, gen)
		if err != nil {
			return out, err
		}
		out.Candidates = append(out.Candidates, snapshot.candidate)
	}
	return out, nil
}

// PruneHistoryGeneration removes only an explicitly confirmed inactive
// recovery directory. The original index and all authoritative data are
// outside this operation's namespace. No recursive deletion is used.
func PruneHistoryGeneration(ctx context.Context, home, gen, confirmation string) (HistoryPruneResult, error) {
	out := HistoryPruneResult{Generation: gen}
	if !generationPattern.MatchString(gen) || len(confirmation) != 64 {
		return out, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	root, err := openRecoveryRoot(home, false)
	if err != nil {
		return out, err
	}
	defer root.Close()
	lock, err := openRecoveryLock(root)
	if err != nil {
		return out, err
	}
	defer lock.Close()
	active, err := readActiveGeneration(root)
	if err != nil {
		return out, err
	}
	if active == gen {
		return out, ErrHistoryPruneProtected
	}
	if _, err = activeHistoryIndexPath(home); err != nil {
		return out, err
	}
	if _, err = listPruneGenerations(root); err != nil {
		return out, err
	}
	s, err := inspectPruneGeneration(ctx, root, home, active, gen)
	if err != nil {
		return out, err
	}
	if s.candidate.Status != "eligible" {
		return out, ErrHistoryPruneProtected
	}
	if s.candidate.Confirmation != confirmation {
		return out, ErrHistoryPruneChanged
	}
	// Recheck path identity and complete membership before the first removal.
	current, err := readActiveGeneration(root)
	if err != nil || current != active {
		return out, ErrHistoryPruneChanged
	}
	st, err := root.Lstat(gen)
	if err != nil || !os.SameFile(st, s.dir) {
		return out, ErrHistoryPruneChanged
	}
	dir, err := root.Open(gen)
	if err != nil {
		return out, err
	}
	entries, readErr := dir.ReadDir(len(s.files) + 1)
	dir.Close()
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return out, readErr
	}
	if len(entries) != len(s.files) {
		return out, ErrHistoryPruneChanged
	}
	for _, file := range s.files {
		st, err = root.Lstat(filepath.Join(gen, file.name))
		if err != nil || !os.SameFile(st, file.info) || st.Size() != file.info.Size() || !st.ModTime().Equal(file.info.ModTime()) || !st.Mode().IsRegular() {
			return out, ErrHistoryPruneChanged
		}
	}
	// Keep ownership marker until all other known files have been removed.
	sort.SliceStable(s.files, func(i, j int) bool { return s.files[i].name != historyOwnerName && s.files[j].name == historyOwnerName })
	for _, file := range s.files {
		if err = ctx.Err(); err != nil {
			return out, err
		}
		if err = root.Remove(filepath.Join(gen, file.name)); err != nil {
			return out, err
		}
		out.RemovedFiles++
		out.LogicalBytes += file.info.Size()
	}
	if err = root.Remove(gen); err != nil {
		return out, err
	}
	out.Removed = true
	return out, nil
}

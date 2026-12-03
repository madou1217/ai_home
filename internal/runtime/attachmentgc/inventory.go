package attachmentgc

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type FileTotals struct {
	Files        int64 `json:"files"`
	LogicalBytes int64 `json:"logicalBytes"`
}
type InventoryCandidate struct {
	RelativePath string `json:"relativePath"`
	LogicalBytes int64  `json:"logicalBytes"`
	ModifiedAt   int64  `json:"modifiedAt"`
}
type Inventory struct {
	Scope                     string               `json:"scope"`
	Complete                  bool                 `json:"complete"`
	ReferenceCoverageComplete bool                 `json:"referenceCoverageComplete"`
	Limit                     int                  `json:"entryLimit"`
	ExaminedEntries           int                  `json:"examinedEntries"`
	SkippedEntries            int                  `json:"skippedEntries"`
	Reasons                   []string             `json:"incompleteReasons"`
	Total                     FileTotals           `json:"total"`
	Registered                FileTotals           `json:"registered"`
	TrackedWork               FileTotals           `json:"trackedWork"`
	UnreferencedCandidates    FileTotals           `json:"unreferencedCandidates"`
	Unclassified              FileTotals           `json:"unclassified"`
	Candidates                []InventoryCandidate `json:"candidates"`
	CandidateListTruncated    bool                 `json:"candidateListTruncated"`
}

func (t *FileTotals) add(size int64) { t.Files++; t.LogicalBytes += size }
func (i *Inventory) partial(reason string) {
	i.Complete = false
	for _, r := range i.Reasons {
		if r == reason {
			return
		}
	}
	i.Reasons = append(i.Reasons, reason)
}

type inventoryScanner struct {
	ctx           context.Context
	root          *os.Root
	base          string
	now           time.Time
	refs, tracked map[string]struct{}
	out           *Inventory
}

func inspectInventory(ctx context.Context, path string, paths inspectionPaths, now time.Time) Inventory {
	out := Inventory{Scope: "aih_chat_attachments", Complete: true, ReferenceCoverageComplete: paths.complete, Limit: inventoryEntryLimit, Reasons: []string{}, Candidates: []InventoryCandidate{}}
	if !paths.complete {
		out.partial("reference_coverage_incomplete")
	}
	if !filepath.IsAbs(path) {
		out.partial("root_unavailable")
		return out
	}
	real, err := filepath.EvalSymlinks(path)
	if os.IsNotExist(err) {
		return out
	}
	if err != nil {
		out.partial("root_unavailable")
		return out
	}
	root, err := os.OpenRoot(real)
	if err != nil {
		out.partial("root_unavailable")
		return out
	}
	defer root.Close()
	fold := func(m map[string]struct{}) map[string]struct{} {
		result := make(map[string]struct{}, len(m))
		for p := range m {
			result[strings.ToLower(filepath.Clean(p))] = struct{}{}
		}
		return result
	}
	scan := inventoryScanner{ctx: ctx, root: root, base: real, now: now, refs: fold(paths.registered), tracked: fold(paths.tracked), out: &out}
	scan.walk(".", 0)
	return out
}
func (s *inventoryScanner) walk(rel string, depth int) {
	if s.ctx.Err() != nil {
		s.out.partial("deadline")
		return
	}
	f, err := s.root.Open(rel)
	if err != nil {
		s.out.partial("directory_unreadable")
		return
	}
	defer f.Close()
	for s.out.ExaminedEntries < inventoryEntryLimit {
		if s.ctx.Err() != nil {
			s.out.partial("deadline")
			return
		}
		entries, err := f.ReadDir(min(128, inventoryEntryLimit-s.out.ExaminedEntries))
		for _, e := range entries {
			if s.out.ExaminedEntries >= inventoryEntryLimit {
				s.out.partial("entry_limit")
				return
			}
			s.out.ExaminedEntries++
			name := filepath.Join(rel, e.Name())
			info, err := s.root.Lstat(name)
			if err != nil {
				s.out.SkippedEntries++
				s.out.partial("entry_unreadable")
				continue
			}
			if info.IsDir() {
				// Only the product's known flat video-frame directories and upload
				// batches are traversed; arbitrary nested provider trees are excluded.
				if depth == 0 && (isUploadDirectory(e.Name()) || strings.HasSuffix(e.Name(), ".frames")) ||
					depth == 1 && isUploadDirectory(filepath.Base(rel)) && (strings.HasSuffix(e.Name(), ".frames") || isFrameStaging(e.Name())) {
					s.walk(name, depth+1)
				} else {
					s.out.SkippedEntries++
					s.out.partial("unknown_directory")
				}
				continue
			}
			if !info.Mode().IsRegular() {
				s.out.SkippedEntries++
				s.out.partial("nonregular_entry")
				continue
			}
			s.file(name, info)
		}
		if err == io.EOF {
			return
		}
		if err != nil {
			s.out.partial("directory_unreadable")
			return
		}
	}
	s.out.partial("entry_limit")
}
func isUploadDirectory(n string) bool {
	return strings.HasPrefix(n, uploadPrefix) && uploadIDPattern.MatchString(strings.TrimPrefix(n, uploadPrefix))
}
func isFrameStaging(n string) bool {
	_, suffix, ok := strings.Cut(n, ".frames.")
	return ok && uploadFrameStaging.MatchString(suffix)
}
func (s *inventoryScanner) file(rel string, info os.FileInfo) {
	p := strings.ToLower(filepath.Join(s.base, rel))
	s.out.Total.add(info.Size())
	// A frame is associated with its registered or queued parent video.
	owner := p
	for d := filepath.Dir(p); d != strings.ToLower(s.base) && d != filepath.Dir(d); d = filepath.Dir(d) {
		if strings.HasSuffix(d, ".frames") {
			owner = strings.TrimSuffix(d, ".frames")
			break
		}
	}
	if hasPath(s.refs, p) || hasPath(s.refs, owner) {
		s.out.Registered.add(info.Size())
		return
	}
	if hasPath(s.tracked, p) || hasPath(s.tracked, owner) || trackedAncestor(s.tracked, p, s.base) {
		s.out.TrackedWork.add(info.Size())
		return
	}
	if !s.out.ReferenceCoverageComplete || s.now.Sub(info.ModTime()) < uploadGrace || strings.HasPrefix(filepath.Base(rel), ".") {
		s.out.Unclassified.add(info.Size())
		return
	}
	// This is only an observation, not proof of ownership or safe deletion.
	s.out.UnreferencedCandidates.add(info.Size())
	if len(s.out.Candidates) < inventoryCandidateLimit {
		s.out.Candidates = append(s.out.Candidates, InventoryCandidate{RelativePath: filepath.ToSlash(rel), LogicalBytes: info.Size(), ModifiedAt: info.ModTime().UnixMilli()})
	} else {
		s.out.CandidateListTruncated = true
	}
}
func hasPath(m map[string]struct{}, p string) bool { _, ok := m[p]; return ok }
func trackedAncestor(m map[string]struct{}, p, base string) bool {
	for d := filepath.Dir(p); d != strings.ToLower(base) && d != filepath.Dir(d); d = filepath.Dir(d) {
		if hasPath(m, d) {
			return true
		}
	}
	return false
}

package attachmentgc

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var errChanged = errors.New("attachment_cleanup_identity_changed")

const maxFrames = 64

var frameArtifactName = regexp.MustCompile(`^(?:frame-[0-9]+|f[0-9]+)\.jpg$`)

type entry struct {
	Name      string
	ID        string
	Size      int64
	Modified  int64
	Directory bool
}
type snapshot struct {
	Root, RootID, Name string
	File, Frames       *entry
	Children           []entry
}

func cleanAbsolute(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && filepath.Base(path) != "." && filepath.Base(path) != string(filepath.Separator)
}
func leaf(name string) bool {
	return name != "" && name != "." && name != ".." && filepath.Base(name) == name && !strings.ContainsAny(name, "/\\\x00")
}
func (s snapshot) validFor(path string) bool {
	if !cleanAbsolute(path) || !cleanAbsolute(s.Root) || !leaf(s.Name) || s.Name != filepath.Base(path) || s.RootID == "" || len(s.Children) > maxFrames {
		return false
	}
	if s.File != nil && (s.File.Name != s.Name || s.File.ID == "" || s.File.Directory) {
		return false
	}
	if s.Frames == nil {
		return len(s.Children) == 0
	}
	if s.Frames.Name != s.Name+".frames" || s.Frames.ID == "" || !s.Frames.Directory {
		return false
	}
	seen := map[string]bool{}
	for _, child := range s.Children {
		if !leaf(child.Name) || child.ID == "" || child.Directory || seen[child.Name] {
			return false
		}
		seen[child.Name] = true
	}
	return true
}
func observe(root *os.Root, name string, directory bool) (*entry, error) {
	info, err := root.Lstat(name)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if directory && !info.IsDir() || !directory && !info.Mode().IsRegular() {
		return nil, errChanged
	}
	id, err := identity(root, name, info)
	if err != nil || id == "" {
		return nil, errChanged
	}
	return &entry{Name: filepath.Base(name), ID: id, Size: info.Size(), Modified: info.ModTime().UnixNano(), Directory: directory}, nil
}
func capture(path string) (snapshot, error) {
	var s snapshot
	if !cleanAbsolute(path) || !leaf(filepath.Base(path)) {
		return s, errChanged
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return s, err
	}
	parent = filepath.Clean(parent)
	root, err := os.OpenRoot(parent)
	if err != nil {
		return s, err
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil {
		return s, err
	}
	id, err := identity(root, ".", info)
	if err != nil || id == "" {
		return s, errChanged
	}
	s = snapshot{Root: parent, RootID: id, Name: filepath.Base(path)}
	s.File, err = observe(root, s.Name, false)
	if err != nil {
		return s, err
	}
	frames := s.Name + ".frames"
	s.Frames, err = observe(root, frames, true)
	if err != nil || s.Frames == nil {
		return s, err
	}
	children, err := listFrames(root, frames)
	if err != nil {
		return s, err
	}
	for _, name := range children {
		child, err := observe(root, filepath.Join(frames, name), false)
		if err != nil {
			return s, err
		}
		if child == nil {
			return s, errChanged
		}
		s.Children = append(s.Children, *child)
	}
	return s, nil
}
func listFrames(root *os.Root, name string) ([]string, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(maxFrames + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) > maxFrames {
		return nil, errChanged
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if !leaf(e.Name()) || !e.Type().IsRegular() || (e.Name() != "metadata.json" && !frameArtifactName.MatchString(e.Name())) {
			return nil, errChanged
		}
		out = append(out, e.Name())
	}
	return out, nil
}
func verify(root *os.Root, path string, want *entry, directory bool) (bool, error) {
	current, err := observe(root, path, directory)
	if err != nil {
		return false, err
	}
	if current == nil {
		return false, nil
	}
	if want == nil || current.ID != want.ID || (!directory && (current.Size != want.Size || current.Modified != want.Modified)) {
		return false, errChanged
	}
	return true, nil
}
func remove(s snapshot) error {
	// Root identity prevents a replacement parent from acquiring authority.
	root, err := os.OpenRoot(s.Root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil {
		return err
	}
	id, err := identity(root, ".", info)
	if err != nil || id != s.RootID {
		return errChanged
	}
	file, err := verify(root, s.Name, s.File, false)
	if err != nil {
		return err
	}
	framesName := s.Name + ".frames"
	frames, err := verify(root, framesName, s.Frames, true)
	if err != nil {
		return err
	}
	var remaining []string
	expected := map[string]entry{}
	for _, c := range s.Children {
		expected[c.Name] = c
	}
	if frames {
		remaining, err = listFrames(root, framesName)
		if err != nil {
			return err
		}
		for _, name := range remaining {
			want, ok := expected[name]
			if !ok {
				return errChanged
			}
			if _, err := verify(root, filepath.Join(framesName, name), &want, false); err != nil {
				return err
			}
		}
	}
	// Validate all existing entries before mutating any. No recursive removal:
	// unknown/nested/new sidecar files are never swept.
	for _, name := range remaining {
		want := expected[name]
		path := filepath.Join(framesName, name)
		if _, err := verify(root, framesName, s.Frames, true); err != nil {
			return err
		}
		exists, err := verify(root, path, &want, false)
		if err != nil {
			return err
		}
		if exists {
			if err := root.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	if frames {
		exists, err := verify(root, framesName, s.Frames, true)
		if err != nil {
			return err
		}
		if exists {
			if err := root.Remove(framesName); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	if file {
		exists, err := verify(root, s.Name, s.File, false)
		if err != nil {
			return err
		}
		if exists {
			if err := root.Remove(s.Name); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

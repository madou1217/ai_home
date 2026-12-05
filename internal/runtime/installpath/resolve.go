// Package installpath resolves physical installation paths across host platforms.
package installpath

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Resolve returns the physical path. On Windows, Go represents NTFS junctions
// as ModeIrregular instead of ModeSymlink.
// Resolve each supported link with Readlink before the final standard-library
// canonicalization. Unknown reparse points, unreadable links and cycles fail closed.
func Resolve(path string) (string, error) {
	if runtime.GOOS != "windows" {
		return filepath.EvalSymlinks(path)
	}
	links := 0
	active := make(map[string]bool)
	fail := func(path, message string) (string, error) {
		return "", &os.PathError{Op: "evalsymlinks", Path: path, Err: errors.New(message)}
	}
	var walk func(string) (string, error)
	walk = func(path string) (string, error) {
		if !filepath.IsAbs(path) {
			return fail(path, "installation link target is not absolute")
		}
		volume := filepath.VolumeName(path)
		current := volume + string(filepath.Separator)
		parts := strings.FieldsFunc(path[len(volume):], func(ch rune) bool { return ch == '/' || ch == '\\' })
		for index, part := range parts {
			switch part {
			case ".":
				continue
			case "..":
				current = filepath.Dir(current)
				continue
			}
			current = filepath.Join(current, part)
			info, err := os.Lstat(current)
			if err != nil {
				return "", err
			}
			if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				key := strings.ToLower(filepath.Clean(current))
				if active[key] {
					return fail(current, "installation filesystem link cycle")
				}
				links++
				if links > 64 {
					return fail(current, "installation filesystem link depth exceeded")
				}
				target, err := os.Readlink(current)
				if err != nil {
					return "", err
				}
				if !filepath.IsAbs(target) {
					if target == "" || filepath.VolumeName(target) != "" || os.IsPathSeparator(target[0]) {
						return fail(current, "installation link target is not a supported relative path")
					}
					// Preserve target components until the walk resolves links before '..'.
					target = filepath.Dir(current) + string(filepath.Separator) + target
				}
				active[key] = true
				current, err = walk(target)
				delete(active, key)
				if err != nil {
					return "", err
				}
				info, err = os.Lstat(current)
				if err != nil {
					return "", err
				}
			}
			if index < len(parts)-1 && !info.IsDir() {
				return fail(current, "installation link path component is not a directory")
			}
		}
		return filepath.EvalSymlinks(current)
	}
	return walk(path)
}

package remoteconnector

import (
	"path"
	"strings"
	"unicode/utf8"
)

// SafeRelativeLinkTarget permits only relative symlink targets whose traversal
// never escapes above the workspace root. Any ".." after a named segment is
// rejected because POSIX symlink resolution expands an earlier symlink before
// evaluating trailing ".." components, which would otherwise allow chained
// symlinks to escape the workspace root.
func SafeRelativeLinkTarget(linkPath, target string) bool {
	if target == "" || len(target) > 4096 || path.IsAbs(target) || !utf8.ValidString(target) || strings.ContainsAny(target, "\\\x00") {
		return false
	}
	if linkPath == "" || path.IsAbs(linkPath) || strings.ContainsAny(linkPath, "\\\x00") {
		return false
	}
	parent := path.Dir(path.Clean(linkPath))
	if parent == ".." || strings.HasPrefix(parent, "../") {
		return false
	}
	depth := 0
	if parent != "." {
		depth = strings.Count(parent, "/") + 1
	}
	named := false
	for _, part := range strings.Split(target, "/") {
		switch part {
		case "", ".":
		case "..":
			if named || depth == 0 {
				return false
			}
			depth--
		default:
			named = true
			depth++
		}
	}
	cleaned := path.Clean(path.Join(parent, target))
	if cleaned == "" || path.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return false
	}
	return true
}

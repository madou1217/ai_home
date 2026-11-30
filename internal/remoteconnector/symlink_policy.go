package remoteconnector

import (
	"path"
	"strings"
	"unicode/utf8"
)

// SafeRelativeLinkTarget permits leading ".." only within the root. A named component before
// ".." may itself resolve through a link and therefore cannot be normalized.
func SafeRelativeLinkTarget(linkPath, target string) bool {
	if target == "" || len(target) > 4096 || path.IsAbs(target) || !utf8.ValidString(target) || strings.ContainsAny(target, "\\\x00") {
		return false
	}
	depth := 0
	if parent := path.Dir(linkPath); parent != "." {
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
		}
	}
	return true
}

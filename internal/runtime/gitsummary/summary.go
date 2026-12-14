// Package gitsummary reads local Git status and tracking data in one snapshot.
// The caller authorizes the root and supplies its bounded, C-locale Git runner.
package gitsummary

import (
	"regexp"
	"strconv"
	"strings"
)

// Runner returns stdout and whether the command exited successfully. Optional
// commands may exit nonzero, but timeouts and transport errors still propagate.
type Runner func(args []string, optional bool) (string, bool, error)

type Summary struct {
	Branch, Upstream string
	Ahead, Behind    int
	// Files contains only porcelain=v1 -z file records, including rename pairs.
	Files string
}

// A ref cannot contain spaces, '[' or '..'. Special states (unborn, detached,
// missing upstream) and unknown formats fall back to Git's explicit queries.
var tracking = regexp.MustCompile(`^\[(?:ahead (\d+)(?:, behind (\d+))?|behind (\d+))\]$`)

func Read(run Runner) (Summary, error) {
	output, _, err := run([]string{"status", "--porcelain=v1", "-z", "--branch", "--ahead-behind"}, false)
	if err != nil {
		return Summary{}, err
	}
	files := output
	if header, rest, ok := strings.Cut(output, "\x00"); ok && strings.HasPrefix(header, "## ") {
		files = rest
		if result, ok := parseHeader(header[3:]); ok {
			result.Files = files
			return result, nil
		}
	}
	return readTracking(run, files)
}

func parseHeader(header string) (Summary, bool) {
	refs, counts, hasCounts := strings.Cut(header, " ")
	branch, upstream, tracked := strings.Cut(refs, "...")
	if branch == "" || (tracked && upstream == "") {
		return Summary{}, false
	}
	result := Summary{Branch: branch, Upstream: upstream}
	if !hasCounts {
		return result, true
	}
	m := tracking.FindStringSubmatch(counts)
	if !tracked || m == nil {
		return Summary{}, false
	}
	result.Ahead, _ = strconv.Atoi(m[1])
	result.Behind, _ = strconv.Atoi(m[2] + m[3])
	return result, true
}

func readTracking(run Runner, files string) (Summary, error) {
	branch, _, err := run([]string{"branch", "--show-current"}, false)
	if err != nil {
		return Summary{}, err
	}
	result := Summary{Branch: strings.TrimSpace(branch), Files: files}
	if result.Branch == "" {
		result.Branch = "HEAD"
	}
	upstream, ok, err := run([]string{"rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"}, true)
	if err != nil || !ok || strings.TrimSpace(upstream) == "" {
		return result, err
	}
	result.Upstream = strings.TrimSpace(upstream)
	counts, ok, err := run([]string{"rev-list", "--left-right", "--count", "HEAD...@{upstream}"}, true)
	if fields := strings.Fields(counts); ok && len(fields) == 2 {
		result.Ahead, _ = strconv.Atoi(fields[0])
		result.Behind, _ = strconv.Atoi(fields[1])
	}
	return result, err
}

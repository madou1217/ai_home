package chatruntime

import (
	"context"
	"fmt"
	"strings"
)

// CheckpointReview describes an immutable tree, not the live working directory.
type CheckpointReview struct {
	Tree       string
	Base       string
	Files      []CheckpointChangedFile
	TotalFiles int
}

// DescribeReview reads the exact commit and its parent using NUL-delimited paths.
// No index or worktree mutation is performed.
func (c *WorkspaceCheckpoints) DescribeReview(ctx context.Context, commit string, limit int, comparisonBases ...string) (*CheckpointReview, error) {
	if c == nil || c.runner == nil {
		return nil, NewError("workspace_checkpoints_unavailable", 409, nil)
	}
	if !checkpointCommitRegex.MatchString(commit) {
		return nil, ErrInvalid("invalid_checkpoint")
	}
	if limit < 1 || limit > 500 {
		limit = 500
	}
	comparison := ""
	if len(comparisonBases) > 1 {
		return nil, ErrInvalid("invalid_review_baseline")
	}
	if len(comparisonBases) == 1 {
		comparison = strings.TrimSpace(comparisonBases[0])
		if comparison != "" && !checkpointCommitRegex.MatchString(comparison) {
			return nil, ErrInvalid("invalid_review_baseline")
		}
	}
	quoted := checkpointShQuote(commit)
	diff := "git diff-tree --root --no-commit-id --no-renames --name-status -r -z " + quoted
	if comparison != "" {
		diff = "git diff-tree --no-commit-id --no-renames --name-status -r -z " + checkpointShQuote(comparison) + " " + quoted
	}
	script := strings.Join([]string{
		"set -eu",
		"top=$(git rev-parse --show-toplevel)",
		"cd \"$top\"",
		"git show -s --format='%T%n%P' " + quoted,
		diff,
	}, "\n")
	res, err := c.runner.Run(ctx, script)
	if err != nil {
		return nil, err
	}
	if res.Code != 0 {
		return nil, checkpointFailure(res, "checkpoint_review_failed")
	}
	parts := strings.SplitN(res.Stdout, "\n", 3)
	if len(parts) != 3 || !checkpointCommitRegex.MatchString(parts[0]) {
		return nil, fmt.Errorf("checkpoint_review_invalid_metadata")
	}
	result := &CheckpointReview{Tree: parts[0], Files: []CheckpointChangedFile{}}
	if parents := strings.Fields(parts[1]); len(parents) > 0 {
		if !checkpointCommitRegex.MatchString(parents[0]) {
			return nil, fmt.Errorf("checkpoint_review_invalid_parent")
		}
		result.Base = parents[0]
	}
	if comparison != "" {
		result.Base = comparison
	}
	entries := strings.Split(strings.TrimSuffix(parts[2], "\x00"), "\x00")
	if len(entries) == 1 && entries[0] == "" {
		return result, nil
	}
	if len(entries)%2 != 0 {
		return nil, fmt.Errorf("checkpoint_review_invalid_paths")
	}
	result.TotalFiles = len(entries) / 2
	for i := 0; i+1 < len(entries) && len(result.Files) < limit; i += 2 {
		result.Files = append(result.Files, CheckpointChangedFile{Status: entries[i], Path: entries[i+1]})
	}
	return result, nil
}

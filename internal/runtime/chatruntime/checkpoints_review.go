package chatruntime

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ErrReviewCheckpoint is a positive Git finding, not a command or transport failure.
var ErrReviewCheckpoint = errors.New("checkpoint_review_object_missing_or_invalid")

// CheckpointReview describes an immutable tree, not the live working directory.
type CheckpointReview struct {
	Tree       string
	Base       string
	Files      []CheckpointChangedFile
	TotalFiles int
}

// Read raw headers: %P and a one-commit diff silently treat a shallow boundary
// as a root. Check explicit missing-object markers rather than interpreting
// every failing Git command (including a transient I/O error) as data loss.
const describeReviewScript = `set -eu
export GIT_NO_REPLACE_OBJECTS=1 GIT_NO_LAZY_FETCH=1
top=$(git rev-parse --show-toplevel)
cd "$top"
require_object() {
    kind=$(printf '%s\n' "$1" | git cat-file --batch-check='%(objecttype)') || exit 1
    case "$kind" in
        "$2") ;;
        "$1 missing"|commit|tag|tree|blob) exit 42 ;;
        *) exit 1 ;;
    esac
}
commit_headers() {
    require_object "$1" commit
    git cat-file commit "$1" | awk '
        NR == 1 && $1 != "tree" {exit 1}
        NR == 1 || $1 == "parent" {
            if (NF != 2 || $2 !~ /^[0-9a-f]+$/ || (length($2) != 40 && length($2) != 64)) exit 42
            print $2; next
        }
        {exit}'
}
headers=$(commit_headers "$candidate")
set -f
set -- $headers
[ "$#" -ge 1 ] || exit 1
[ "$#" -le 2 ] || exit 42
tree=$1
require_object "$tree" tree
parent=${2:-}
base=${comparison:-$parent}
base_tree=
printf '%s\n%s\n' "$tree" "$parent"
if [ -n "$base" ]; then
    base_headers=$(commit_headers "$base")
    base_tree=${base_headers%%[[:space:]]*}
    [ -n "$base_tree" ] || exit 1
    require_object "$base_tree" tree
    set -- "$base_tree" "$tree"
else
    set -- --root "$candidate"
fi
git diff-tree --no-commit-id --no-renames --name-status -r -z "$@" && exit 0
# Only walk the named trees on a failed diff. Never walk history, fetch objects,
# or return path names as diagnostic output.
git rev-list --objects --no-object-names --no-walk --filter=blob:none --missing=print "$tree" ${base_tree:+"$base_tree"} |
    awk '/^\?[0-9a-f]+$/ {missing=1} END {if (missing) exit 42}'
exit 1`

// DescribeReview reads the exact commit and its parent using NUL-delimited paths.
// No index or worktree mutation is performed.
func (c *WorkspaceCheckpoints) DescribeReview(ctx context.Context, commit string, limit int, comparisonBases ...string) (*CheckpointReview, error) {
	if c == nil || c.runner == nil {
		return nil, NewError("workspace_checkpoints_unavailable", 409, nil)
	}
	if !publicationObjectID.MatchString(commit) {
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
		if comparison != "" && !publicationObjectID.MatchString(comparison) {
			return nil, ErrInvalid("invalid_review_baseline")
		}
	}
	script := "candidate=" + checkpointShQuote(commit) + "\ncomparison=" + checkpointShQuote(comparison) + "\n" + describeReviewScript
	res, err := c.runner.Run(ctx, script)
	if err != nil {
		return nil, err
	}
	if res.Code == 42 {
		return nil, ErrReviewCheckpoint
	}
	if res.Code != 0 {
		return nil, checkpointFailure(res, "checkpoint_review_failed")
	}
	parts := strings.SplitN(res.Stdout, "\n", 3)
	if len(parts) != 3 || !publicationObjectID.MatchString(parts[0]) {
		return nil, fmt.Errorf("checkpoint_review_invalid_metadata")
	}
	result := &CheckpointReview{Tree: parts[0], Files: []CheckpointChangedFile{}}
	if parents := strings.Fields(parts[1]); len(parents) > 0 {
		if len(parents) != 1 || !publicationObjectID.MatchString(parents[0]) {
			return nil, fmt.Errorf("%w: checkpoint_review_invalid_parent", ErrReviewCheckpoint)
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

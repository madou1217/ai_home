package chatruntime

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var ErrPublicationConflict = errors.New("publication_ref_conflict")
var publicationBranchRef = regexp.MustCompile("^refs/heads/aih/requirements/[a-f0-9]{64}/[a-zA-Z0-9_-]{1,96}-r[1-9][0-9]*-[a-f0-9]{12}$")
var publicationReceiptRef = regexp.MustCompile("^refs/aih/publications/[a-f0-9]{64}/[a-f0-9]{64}$")
var publicationObjectID = regexp.MustCompile("^([a-f0-9]{40}|[a-f0-9]{64})$")

// PublicationTarget refers exclusively to the frozen review commit.
type PublicationTarget struct {
	SourceRef, ReceiptRef, Commit, Tree, OperationID string
}

// Publication creates both refs in one Git transaction, or reads the winning
// transaction's receipt. An empty tag body is a read-only request.
func (c *WorkspaceCheckpoints) Publication(ctx context.Context, target PublicationTarget, receiptJSON []byte, createAt int64) ([]byte, error) {
	if c == nil || c.runner == nil {
		return nil, NewError("workspace_checkpoints_unavailable", 409, nil)
	}
	if !publicationBranchRef.MatchString(target.SourceRef) || !publicationReceiptRef.MatchString(target.ReceiptRef) ||
		!publicationObjectID.MatchString(target.Commit) || !publicationObjectID.MatchString(target.Tree) ||
		!strings.HasSuffix(target.ReceiptRef, "/"+target.OperationID) || len(target.OperationID) != 64 {
		return nil, ErrInvalid("invalid_git_publication")
	}
	tag := ""
	if createAt > 0 {
		if len(receiptJSON) == 0 || len(receiptJSON) > 16384 {
			return nil, ErrInvalid("invalid_publication_receipt")
		}
		tag = fmt.Sprintf("object %s\ntype commit\ntag %s\ntagger AI Home <aih@localhost> %d +0000\n\n%s\n", target.Commit, target.OperationID, createAt/1000, receiptJSON)
	}
	script := fmt.Sprintf("src=%s\nreceipt=%s\ncommit=%s\ntree=%s\ntag=%s\n", checkpointShQuote(target.SourceRef), checkpointShQuote(target.ReceiptRef), checkpointShQuote(target.Commit), checkpointShQuote(target.Tree), checkpointShQuote(tag)) + gitPublicationScript
	result, err := c.runner.Run(ctx, script)
	if err != nil {
		return nil, err
	}
	if result.Code == 42 {
		return nil, ErrPublicationConflict
	}
	if result.Code != 0 {
		return nil, checkpointFailure(result, "source_publication_failed")
	}
	if result.Stdout == "AVAILABLE\n" {
		return nil, nil
	}
	metadata, body, ok := strings.Cut(result.Stdout, "\n\n")
	lines := strings.Split(metadata, "\n")
	if !ok || len(lines) != 4 || lines[0] != "object "+target.Commit || lines[1] != "type commit" || lines[2] != "tag "+target.OperationID ||
		!strings.HasPrefix(lines[3], "tagger ") || strings.TrimSpace(body) == "" {
		return nil, ErrPublicationConflict
	}
	return []byte(strings.TrimSpace(body)), nil
}

const gitPublicationScript = `set -eu
export GIT_NO_REPLACE_OBJECTS=1
git rev-parse --git-dir >/dev/null
[ "$(git cat-file -t "$commit" 2>/dev/null)" = commit ] || exit 42
[ "$(git rev-parse --verify "$commit^{tree}" 2>/dev/null)" = "$tree" ] || exit 42
check_refs() {
	if git symbolic-ref -q "$src" >/dev/null 2>&1 || git symbolic-ref -q "$receipt" >/dev/null 2>&1; then exit 42; fi
	source_oid=$(git show-ref --verify --hash "$src" 2>/dev/null || :)
	receipt_oid=$(git show-ref --verify --hash "$receipt" 2>/dev/null || :)
}
check_refs
if [ -z "$source_oid" ] && [ -z "$receipt_oid" ]; then
	worktrees=$(git worktree list --porcelain) || exit 43
	if printf '%s\n' "$worktrees" | grep -Fxq "branch $src"; then exit 42; fi
	if [ -z "$tag" ]; then printf 'AVAILABLE\n'; exit 0; fi
	tag_oid=$(printf '%s' "$tag" | git mktag) || exit 43
	# A competing identical request may win either check. Re-read both refs
	# after a failed create to return the first durable receipt unchanged.
	if ! printf '%s\n' start "create $src $commit" "create $receipt $tag_oid" prepare commit | git update-ref --no-deref --stdin >/dev/null; then
		check_refs
		[ -n "$source_oid" ] || [ -n "$receipt_oid" ] || exit 43
	else
		check_refs
	fi
fi
[ "$source_oid" = "$commit" ] && [ -n "$receipt_oid" ] || exit 42
[ "$(git cat-file -t "$receipt_oid" 2>/dev/null)" = tag ] || exit 42
size=$(git cat-file -s "$receipt_oid") || exit 42
[ "$size" -le 32768 ] || exit 42
git cat-file tag "$receipt_oid"`

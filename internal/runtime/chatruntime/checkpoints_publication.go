package chatruntime

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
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
	ReceiptOID                                       string // optional, read-only pin of the original annotated tag
}

func publicationTag(target PublicationTarget, receiptJSON []byte, createAt int64) string {
	return fmt.Sprintf("object %s\ntype commit\ntag %s\ntagger AI Home <aih@localhost> %d +0000\n\n%s\n", target.Commit, target.OperationID, createAt/1000, receiptJSON)
}

// MatchesReceipt binds the tagger and timestamp as well as the JSON body.
// The algorithm follows the repository's Git object format, not a choice by
// the pin writer. No object is created or installed by this calculation.
func (target PublicationTarget) MatchesReceipt(receiptJSON []byte, publishedAt int64) bool {
	tag := publicationTag(target, receiptJSON, publishedAt)
	object := []byte(fmt.Sprintf("tag %d\x00%s", len(tag), tag))
	switch len(target.Commit) {
	case 40:
		return target.ReceiptOID == fmt.Sprintf("%x", sha1.Sum(object))
	case 64:
		return target.ReceiptOID == fmt.Sprintf("%x", sha256.Sum256(object))
	}
	return false
}

// Publication creates both refs in one Git transaction, or reads the winning
// transaction's receipt. An empty tag body is a read-only request.
func (c *WorkspaceCheckpoints) Publication(ctx context.Context, target PublicationTarget, receiptJSON []byte, createAt int64) ([]byte, error) {
	if c == nil || c.runner == nil {
		return nil, NewError("workspace_checkpoints_unavailable", 409, nil)
	}
	if !publicationBranchRef.MatchString(target.SourceRef) || !publicationReceiptRef.MatchString(target.ReceiptRef) ||
		!publicationObjectID.MatchString(target.Commit) || !publicationObjectID.MatchString(target.Tree) ||
		(target.ReceiptOID != "" && (createAt != 0 || !publicationObjectID.MatchString(target.ReceiptOID) || c.Kind() != "local")) ||
		!strings.HasSuffix(target.ReceiptRef, "/"+target.OperationID) || len(target.OperationID) != 64 {
		return nil, ErrInvalid("invalid_git_publication")
	}
	tag := ""
	if createAt > 0 {
		if len(receiptJSON) == 0 || len(receiptJSON) > 16384 {
			return nil, ErrInvalid("invalid_publication_receipt")
		}
		tag = publicationTag(target, receiptJSON, createAt)
	}
	script := fmt.Sprintf("src=%s\nreceipt=%s\ncommit=%s\ntree=%s\ntag=%s\npin=%s\n", checkpointShQuote(target.SourceRef), checkpointShQuote(target.ReceiptRef), checkpointShQuote(target.Commit), checkpointShQuote(target.Tree), checkpointShQuote(tag), checkpointShQuote(target.ReceiptOID)) + gitPublicationScript
	if target.ReceiptOID != "" {
		// Don't let an administrative shell redirect a pinned read through
		// GIT_DIR, alternate objects, replace refs or configuration variables.
		script = `exec env -i PATH="$PATH" LC_ALL=C GIT_OPTIONAL_LOCKS=0 GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_ALLOW_PROTOCOL= sh -c ` + checkpointShQuote(script)
	}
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
export GIT_NO_REPLACE_OBJECTS=1 GIT_NO_LAZY_FETCH=1 GIT_TERMINAL_PROMPT=0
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
[ -z "$pin" ] || [ "$receipt_oid" = "$pin" ] || exit 42
[ "$source_oid" = "$commit" ] && [ -n "$receipt_oid" ] || exit 42
[ "$(git cat-file -t "$receipt_oid" 2>/dev/null)" = tag ] || exit 42
size=$(git cat-file -s "$receipt_oid") || exit 42
[ "$size" -le 32768 ] || exit 42
git cat-file tag "$receipt_oid"`

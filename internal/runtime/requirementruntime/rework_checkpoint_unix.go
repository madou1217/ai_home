//go:build darwin || linux

package requirementruntime

import (
	"context"
	"regexp"
	"strings"

	"github.com/madou1217/ai_home/application/requirements"
)

var checkpointOwner = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,96}$`)

// Never trust a SHA from the plan alone. Check that its direct checkpoint
// still belongs to the originating requirement or the exact prior Do session.
func (*CheckpointSubmitter) VerifyReworkCheckpoint(ctx context.Context, item requirements.Requirement, owner, sha string) error {
	if item.WorkspaceKind != requirements.WorkspaceKindLocal || !stageGitOID.MatchString(sha) || !checkpointOwner.MatchString(owner) {
		return requirements.ErrConflict
	}
	prefix := "refs/aih/checkpoints/" + owner + "/"
	rows, err := pinGit(ctx, item.WorkspacePath, "for-each-ref", "--points-at="+sha, "--format=%(refname) %(objectname) %(objecttype) %(symref)", prefix)
	if err == nil {
		for _, row := range strings.Split(rows, "\n") {
			ref, meta, ok := strings.Cut(row, " ")
			seq, owned := strings.CutPrefix(ref, prefix)
			if ok && owned && seq != "" && strings.Trim(seq, "0123456789") == "" && meta == sha+" commit " {
				return nil
			}
		}
	}
	return requirements.ErrConflict
}

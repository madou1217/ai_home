//go:build !darwin && !linux

package requirementruntime

import (
	"context"

	"github.com/madou1217/ai_home/application/requirements"
)

func (*CheckpointSubmitter) publicationRepository(_ context.Context, item requirements.Requirement) (string, string, error) {
	return item.WorkspacePath, "", nil
}

//go:build !darwin && !linux

package attachmentruntime

import (
	"github.com/madou1217/ai_home/internal/runtime/leasedtemp"
	"os"
)

func createSessionDirectory(prefix string) (string, *os.File, error) {
	return leasedtemp.Create(leasedtemp.Attachments, prefix)
}
func releaseSessionDirectory(dir string, lease *os.File) error { return leasedtemp.Release(dir, lease) }

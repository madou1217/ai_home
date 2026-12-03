//go:build !darwin && !linux && !windows

package attachmentgc

import (
	"errors"
	"os"
)

func lockUpload(*os.File) error { return errors.New("attachment upload lease unsupported") }

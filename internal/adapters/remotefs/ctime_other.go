//go:build !darwin && !linux

package remotefs

import "os"

func changeTimeNS(info os.FileInfo) int64 { return 0 }

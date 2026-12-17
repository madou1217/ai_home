// Package egresssource shares the pool source revision between the server
// and read-only launchers. A fast check must not parse the node registry.
package egresssource

import (
	"fmt"
	"os"
	"path/filepath"
)

type Stamp struct {
	mtime int64
	size  int64
}

type Revision [3]Stamp

func Read(home string) Revision {
	var stamps Revision
	for i, path := range []string{"proxy-pool.json", "subscription-aggregator.json", "run/ssh-proxy-endpoints.json"} {
		if info, err := os.Stat(filepath.Join(home, path)); err == nil {
			stamps[i] = Stamp{info.ModTime().UnixNano(), info.Size()}
		}
	}
	return stamps
}

func (r Revision) String() string {
	return fmt.Sprintf("%x:%x/%x:%x/%x:%x", r[0].mtime, r[0].size, r[1].mtime, r[1].size, r[2].mtime, r[2].size)
}

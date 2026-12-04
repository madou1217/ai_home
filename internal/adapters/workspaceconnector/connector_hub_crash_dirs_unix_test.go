//go:build !windows

package workspaceconnector

import (
	"os"
	"path/filepath"
	"testing"
)

func newConnectorHubTestDirs(t *testing.T, base string) (string, string) {
	t.Helper()
	root := filepath.Join(base, "workspace")
	state := filepath.Join(base, "state")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	return root, state
}

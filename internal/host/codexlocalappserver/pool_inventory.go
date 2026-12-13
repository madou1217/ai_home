package codexlocalappserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/platform"
)

// SharedBackend is negative evidence for terminal attribution only. The
// backend may still be a child of the first client, or already reparented.
type SharedBackend struct {
	PID     int
	Clients []int
}

// SharedBackends reads pools with distinct live clients. Unlike livePoolLeases
// it never removes a lease, starts a backend or contacts its endpoint.
func SharedBackends(home string) []SharedBackend {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	root := poolRoot([]string{"AIH_HOME_DIR=" + home})
	dirs, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var shared []SharedBackend
	for _, dir := range dirs {
		key, ok := strings.CutSuffix(dir.Name(), ".leases")
		if !ok || !dir.IsDir() || len(key) != 32 {
			continue
		}
		path := filepath.Join(root, dir.Name())
		files, err := os.ReadDir(path)
		if err != nil || len(files) < 2 {
			continue
		}
		owners := make(map[int]bool)
		for _, file := range files {
			if !file.Type().IsRegular() || !strings.HasSuffix(file.Name(), ".json") {
				continue
			}
			info, err := file.Info()
			if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
				continue
			}
			var lease poolLeaseFile
			raw, err := os.ReadFile(filepath.Join(path, file.Name()))
			if err == nil && json.Unmarshal(raw, &lease) == nil && platform.ProcessAlive(lease.PID) {
				owners[lease.PID] = true
			}
		}
		if len(owners) < 2 {
			continue
		}
		var backend SharedBackend
		for pid := range owners {
			backend.Clients = append(backend.Clients, pid)
		}
		statePath := filepath.Join(root, key+".json")
		if info, err := os.Lstat(statePath); err == nil && info.Mode().IsRegular() && info.Size() <= 4096 {
			if state, ok := readPoolState(statePath); ok && platform.ProcessAlive(state.PID) {
				backend.PID = state.PID
			}
		}
		shared = append(shared, backend)
	}
	return shared
}

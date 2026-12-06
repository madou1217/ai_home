package webuiremotetargetsapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"

	"github.com/madou1217/ai_home/internal/remoteexecution"
)

// Bind a saved choice to its enrolled connector or configured SSH path. Display
// labels, connectivity, credentials and session rotation do not change it.
func workspaceBinding(workspace remoteexecution.WorkspaceFact, connections map[string]connectionFact) string {
	fields := []string{workspace.ID, workspace.Transport, workspace.ConnectionID, workspace.ConnectorID, workspace.RemoteRoot}
	seen := map[string]bool{}
	for id := workspace.ConnectionID; id != "" && !seen[id]; {
		seen[id] = true
		hop, ok := connections[id]
		if !ok {
			break
		}
		port := hop.Port
		if port <= 0 || port > 65535 {
			port = 22
		}
		fields = append(fields, hop.ID, hop.Host, strconv.Itoa(port), hop.User, hop.EgressConnectionID)
		id = hop.EgressConnectionID
	}
	encoded, _ := json.Marshal(fields)
	sum := sha256.Sum256(encoded)
	return "wb-" + hex.EncodeToString(sum[:16])
}

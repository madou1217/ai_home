package sessioninventory

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

// Probe only the inventory-selected socket and exact session. Neither TMUX
// variable is a target argument; compare both to the server's own metadata.
func matchesCurrentPane(ctx context.Context, row persistent.SessionRow, serverPID int) bool {
	if serverPID <= 1 {
		return false
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	const format = "#{socket_path}\t#{pid}\t#{session_id}\t#{session_name}\t#{pane_id}\t#{pane_pid}\t#{pane_dead}"
	cmd := exec.CommandContext(probe, "tmux", "-N", "-u", "-L", row.Socket, "display-message", "-p", "-t", "="+row.Name+":", format)
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	fields := strings.Split(strings.TrimSuffix(string(out), "\n"), "\t")
	if len(fields) != 7 || fields[1] != strconv.Itoa(serverPID) || fields[3] != row.Name ||
		fields[4] != os.Getenv("TMUX_PANE") || fields[5] != strconv.Itoa(row.PanePID) || fields[6] != "0" {
		return false
	}
	sessionID, ok := strings.CutPrefix(fields[2], "$")
	if !ok || sessionID == "" || fields[0]+","+fields[1]+","+sessionID != os.Getenv("TMUX") {
		return false
	}
	// Recheck the full capability (including server start time and pane ID)
	// so a name reused since collection cannot authorize a mailbox access.
	_, _, ok = row.Pane.Size(probe)
	return ok
}

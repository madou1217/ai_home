package collaboration

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

//go:embed assets/dsh-collaboration.mjs
var dshCollaborationSource string

// WriteDSHExtension binds an explicitly selected DSH session and package
// entry. The caller mounts the resulting plugin via an invocation patch,
// never by changing a shared profile.
func WriteDSHExtension(w io.Writer, executable, membership, sessionID, entry string, autoTurn bool) error {
	if !validNativeID(sessionID) {
		return errors.New("invalid DSH session ID")
	}
	var err error
	executable, err = filepath.Abs(executable)
	if err != nil {
		return err
	}
	membership, err = filepath.Abs(membership)
	if err != nil {
		return err
	}
	entry, err = filepath.Abs(entry)
	if err != nil {
		return err
	}
	info, err := os.Stat(entry)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("DSH entry file not found")
	}
	config, err := json.Marshal(map[string]any{"executable": executable, "membership": membership, "sessionID": sessionID, "dshEntry": entry, "autoTurn": autoTurn})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "const CONFIG = %s;\n%s", config, dshCollaborationSource)
	return err
}

package collaboration

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
)

//go:embed assets/pi-collaboration.ts
var piCollaborationSource string

// WritePiExtension renders an explicit, session-scoped extension. It never
// installs files into a shared Pi account projection.
func WritePiExtension(w io.Writer, executable, membership string) error {
	executable, err := filepath.Abs(executable)
	if err != nil {
		return err
	}
	membership, err = filepath.Abs(membership)
	if err != nil {
		return err
	}
	config, err := json.Marshal(map[string]string{"executable": executable, "membership": membership})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "const CONFIG = %s;\n%s", config, piCollaborationSource)
	return err
}

package nativeterminal

import (
	"context"
	"io"
	"os"

	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/runtime/titlehost"
)

type nativeTitleSpec struct {
	Home  string `json:"home"`
	Entry Entry  `json:"entry"`
}

// startTitleHost launches the independent renderer child for a native terminal
// session. The child is hot-swapped when the aih executable is replaced on
// disk, so existing sessions pick up new title presentation without restart.
func startTitleHost(home string, entry Entry, output io.Writer, switchEvents <-chan sessionevents.AccountSwitch) func() {
	if intentField(os.Getenv("AIH_RUNTIME_USAGE"), "show") == "0" {
		return func() {}
	}
	config, err := titlehost.EncodeConfig("native", nativeTitleSpec{Home: home, Entry: entry})
	if err != nil {
		return func() {}
	}
	return titlehost.Start(context.Background(), titlehost.Options{
		Config: config,
		Stdout: output,
		Events: switchEvents,
	})
}

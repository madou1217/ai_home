package nativeterminal

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
)

// runTitles consumes existing read models only: no quota refresh or network calls.
// The mux pane title survives attach/detach and is visible to existing collectors.
func runTitles(ctx context.Context, home string, entry Entry, output io.Writer) {
	if intentField(os.Getenv("AIH_RUNTIME_USAGE"), "show") == "0" {
		return
	}
	ticker := time.NewTicker(terminaltitle.DefaultRotateInterval)
	defer ticker.Stop()
	rotator := terminaltitle.NewRotator()
	cache := titleCache{}
	lastWritten := ""
	for {
		current, _, err := readEntryPath(home, entry)
		if err == nil {
			entry = current
		}
		title := rotator.Next(terminaltitle.Build(cache.context(ctx, home, entry)), time.Now())
		if title != "" && title != lastWritten {
			if entry.Mux != "" {
				mux := &multiplexer{path: entry.Mux, env: os.Environ()}
				_, _ = mux.command(ctx, entry.Socket, "select-pane", "-t", entry.Session, "-T", title)
			} else {
				terminaltitle.Write(output, title)
			}
			lastWritten = title
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func readEntryPath(home string, entry Entry) (Entry, map[string]json.RawMessage, error) {
	path, err := entryPath(home, entry.Socket, entry.Session)
	if err != nil {
		return Entry{}, nil, err
	}
	return readEntry(path)
}

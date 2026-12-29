package nativeterminal

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
)

// runTitles consumes existing read models only: no quota refresh or network calls.
// The mux pane title survives attach/detach and is visible to existing collectors.
func runTitles(ctx context.Context, home string, entry Entry, output io.Writer, switchEvents <-chan sessionevents.AccountSwitch) {
	if intentField(os.Getenv("AIH_RUNTIME_USAGE"), "show") == "0" {
		return
	}
	ticker := time.NewTicker(terminaltitle.DefaultRotateInterval)
	defer ticker.Stop()
	rotator := terminaltitle.NewRotator()
	cache := titleCache{}
	lastWritten := ""
	var currentAccount sessionevents.AccountIdentity
	forceWrite := true
	for {
		current, _, err := readEntryPath(home, entry)
		if err == nil {
			entry = current
		}
		displayEntry := entry
		if currentAccount.AccountRef != "" {
			displayEntry.AccountRef = currentAccount.AccountRef
		}
		titleContext := cache.context(ctx, home, displayEntry)
		if currentAccount.Provider != "" {
			titleContext.ProviderLabel = terminaltitle.ProviderLabel(currentAccount.Provider)
			titleContext.AccountID = currentAccount.AccountID
		}
		frames := terminaltitle.Build(titleContext)
		title := ""
		if forceWrite {
			title = rotator.Next(frames, time.Now())
		} else {
			title = rotator.Peek(frames, time.Now())
		}
		// Ticker renders re-assert the pane/terminal title even when unchanged so a
		// provider-written OSC title never permanently hides the carousel.
		if title != "" && (forceWrite || title != lastWritten) {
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
			forceWrite = true
		case event := <-switchEvents:
			forceWrite = false
			currentAccount = event.To
			cache.usage = terminaltitle.UsageSnapshot{}
			cache.usageAt = time.Time{}
			cache.usageSignature = ""
			rotator.AnnounceAccountSwitch(event, time.Now())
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

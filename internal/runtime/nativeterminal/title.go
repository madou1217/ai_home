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

// RunTitleRenderer consumes existing read models only: no quota refresh or
// network calls. It runs inside the independent title renderer process; the
// mux pane title survives attach/detach and is visible to existing collectors.
func RunTitleRenderer(ctx context.Context, home string, entry Entry, output io.Writer, switchEvents <-chan sessionevents.AccountSwitch, heartbeat func()) {
	beat := func() {
		if heartbeat != nil {
			heartbeat()
		}
	}
	beat()
	if intentField(os.Getenv("AIH_RUNTIME_USAGE"), "show") == "0" {
		return
	}
	if output == nil {
		output = os.Stdout
	}
	ticker := time.NewTicker(terminaltitle.DefaultRotateInterval)
	defer ticker.Stop()
	rotator := terminaltitle.NewRotator()
	cache := titleCache{}
	lastWritten := ""
	var currentAccount sessionevents.AccountIdentity
	var currentFrames []terminaltitle.Frame
	working := false
	var spinnerTicker *time.Ticker
	var spinnerC <-chan time.Time
	stopSpinner := func() {
		if spinnerTicker != nil {
			spinnerTicker.Stop()
			spinnerTicker = nil
			spinnerC = nil
		}
	}
	defer stopSpinner()
	writeTitle := func(title string, force bool) {
		if title == "" || (!force && title == lastWritten) {
			return
		}
		if entry.Mux != "" {
			mux := &multiplexer{path: entry.Mux, env: os.Environ()}
			_, _ = mux.command(ctx, entry.Socket, "select-pane", "-t", entry.Session, "-T", title)
		} else {
			terminaltitle.Write(output, title)
		}
		lastWritten = title
	}
	render := func(forceWrite bool) {
		beat()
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
		currentFrames = terminaltitle.Build(titleContext)
		working = terminaltitle.Working(titleContext)
		rotator.SetWorking(working)
		if working {
			if spinnerTicker == nil {
				spinnerTicker = time.NewTicker(terminaltitle.SpinnerInterval)
				spinnerC = spinnerTicker.C
			}
		} else {
			stopSpinner()
		}
		title := ""
		if forceWrite {
			title = rotator.Next(currentFrames, time.Now())
		} else {
			title = rotator.Peek(currentFrames, time.Now())
		}
		// Ticker renders re-assert the pane/terminal title even when unchanged so a
		// provider-written OSC title never permanently hides the carousel.
		writeTitle(title, forceWrite)
	}
	render(true)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			beat()
			render(true)
		case <-spinnerC:
			beat()
			if working {
				writeTitle(rotator.Spin(currentFrames, time.Now()), false)
			}
		case event := <-switchEvents:
			beat()
			currentAccount = event.To
			cache.usage = terminaltitle.UsageSnapshot{}
			cache.usageAt = time.Time{}
			cache.usageSignature = ""
			rotator.AnnounceAccountSwitch(event, time.Now())
			render(false)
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

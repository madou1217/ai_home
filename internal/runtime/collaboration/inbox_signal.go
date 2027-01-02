package collaboration

import (
	"os"
	"path/filepath"

	"github.com/fsnotify/fsnotify"

	"github.com/madou1217/ai_home/internal/runtime/safewatch"
)

const inboxSignalName = "inbox.changed"

// signalInboxChange is deliberately only a wake hint. The SQLite ledger is
// authoritative. Atomic replacement avoids following a stale/symlink marker.
func (s *Store) signalInboxChange() {
	f, err := os.CreateTemp(s.room, ".inbox-notify-")
	if err != nil {
		return
	}
	path := f.Name()
	defer os.Remove(path)
	if err = f.Close(); err != nil {
		return
	}
	_ = os.Rename(path, filepath.Join(s.room, inboxSignalName))
}

// watchInboxChanges watches the directory rather than an inode, since each
// commit replaces the marker. Failure/overflow falls back to reconciliation.
func (s *Store) watchInboxChanges() (*safewatch.Watcher, error) {
	w, err := safewatch.NewWatcher()
	if err != nil {
		return nil, err
	}
	if err = w.Add(s.room); err != nil {
		w.Close()
		return nil, err
	}
	return w, nil
}

func isInboxSignal(event fsnotify.Event) bool {
	return filepath.Base(event.Name) == inboxSignalName &&
		event.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Rename|fsnotify.Remove) != 0
}

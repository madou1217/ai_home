package remoteconnector

import (
	"errors"
	"io/fs"
	"strings"
)

const (
	CapabilityMountWatch    = "workspace.remotefs.watch.v1"
	OperationMountWatch     = "workspace.remotefs.mount.watch"
	RemoteWatchMaxEvents    = 256
	WatchSourceLinuxInotify = "linux-inotify-mutation-v1"
	WatchSourceDarwin       = "darwin-fsnotify-v1"
	WatchSourceWindows      = "windows-fsnotify-v1"
	// Linux ABI masks for subscribed mutation events; not synthetic inotify.
	WatchLinuxMutationMask uint32 = 0x400003ce
	WatchLinuxMoveMask     uint32 = 0x000000c0
)

type MountWatchRequest struct {
	Generation string `json:"generation,omitempty"`
	After      uint64 `json:"after,omitempty"`
	WaitMS     int    `json:"waitMs,omitempty"`
}
type MountWatchEvent struct {
	Sequence     uint64   `json:"sequence"`
	Path         string   `json:"path"`
	Kind         string   `json:"kind"`
	Kinds        []string `json:"kinds,omitempty"`
	NativeMask   uint32   `json:"nativeMask,omitempty"`
	RenameCookie uint32   `json:"renameCookie,omitempty"`
}
type MountWatchResult struct {
	Source      string            `json:"source,omitempty"`
	Generation  string            `json:"generation"`
	Sequence    uint64            `json:"sequence"`
	Reset       bool              `json:"reset"`
	ResetReason string            `json:"resetReason,omitempty"`
	Events      []MountWatchEvent `json:"events,omitempty"`
}

// ValidateMountWatchResult defines the shared cursor contract for consumers.
// A reset never carries events; consumers must invalidate/rescan before
// accepting the new cursor. Unknown event types are not silently discarded.
func ValidateMountWatchResult(req MountWatchRequest, result MountWatchResult) error {
	if result.Generation == "" || len(result.Generation) > 128 || strings.ContainsRune(result.Generation, 0) || len(result.Events) > RemoteWatchMaxEvents {
		return errors.New("invalid watch generation or event count")
	}
	switch result.Source {
	case "", WatchSourceLinuxInotify, WatchSourceDarwin, WatchSourceWindows:
	default:
		return errors.New("unsupported watch event source")
	}
	if result.Reset {
		if len(result.Events) != 0 {
			return errors.New("watch reset cannot include events")
		}
		return nil
	}
	if req.Generation == "" || req.Generation != result.Generation || result.Sequence < req.After || result.ResetReason != "" {
		return errors.New("watch cursor discontinuity")
	}
	next := req.After
	validKind := func(s string) bool {
		switch s {
		case "create", "write", "remove", "rename", "chmod", "change":
			return true
		}
		return false
	}
	for _, e := range result.Events {
		if next == ^uint64(0) || e.Sequence != next+1 {
			return errors.New("watch event discontinuity")
		}
		if len(e.Path) > 4096 || !fs.ValidPath(e.Path) || strings.ContainsAny(e.Path, "\\\x00") || !validKind(e.Kind) || len(e.Kinds) > 5 {
			return errors.New("invalid watch event")
		}
		if result.Source == WatchSourceLinuxInotify {
			if e.NativeMask & ^WatchLinuxMutationMask != 0 || e.NativeMask&(WatchLinuxMutationMask&^0x40000000) == 0 || (e.RenameCookie != 0 && e.NativeMask&WatchLinuxMoveMask == 0) {
				return errors.New("invalid native inotify event")
			}
		} else if e.NativeMask != 0 || e.RenameCookie != 0 {
			return errors.New("native inotify metadata on incompatible source")
		}
		seen := map[string]bool{}
		for _, k := range e.Kinds {
			if !validKind(k) || seen[k] {
				return errors.New("invalid combined watch event kind")
			}
			seen[k] = true
		}
		next = e.Sequence
	}
	if next != result.Sequence {
		return errors.New("watch sequence mismatch")
	}
	return nil
}

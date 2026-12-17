package serveridentity

import (
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const (
	UninstallPath   = "/v0/management/uninstall-guard"
	UninstallHeader = "X-AIH-Uninstall-Reservation"
	ReservationTTL  = 15 * time.Second
)

type UninstallStatus struct {
	OK   bool   `json:"ok"`
	PID  int    `json:"pid"`
	Held bool   `json:"held"`
	Busy string `json:"busy,omitempty"`
}

var reservationName = regexp.MustCompile(`^uninstall-[a-z2-7]{26,64}$`)

// A management request alone must never suffice to freeze a remote host.
// The CLI also proves access to this specific home's private run directory.
func Reservation(home, name string) (os.FileInfo, bool) {
	if !reservationName.MatchString(name) {
		return nil, false
	}
	info, err := os.Lstat(filepath.Join(home, "run", name))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() != 0 {
		return nil, false
	}
	age := time.Since(info.ModTime())
	return info, age >= 0 && age < ReservationTTL
}

// WatchReservation keeps the HTTP response out of http.Server.Shutdown. Watch the
// CLI-owned file instead; losing the CLI, a timeout or a failed stop unblocks
// the schedulers and admission without requiring a second management call.
func WatchReservation(home, name string, proof os.FileInfo, release func()) {
	defer release()
	timer := time.NewTimer(ReservationTTL)
	defer timer.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-timer.C:
			return
		case <-tick.C:
			current, ok := Reservation(home, name)
			if !ok || !os.SameFile(current, proof) {
				return
			}
		}
	}
}

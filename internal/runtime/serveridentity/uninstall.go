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

var reservationName = regexp.MustCompile(`^uninstall-[a-z2-7]{26}$`)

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

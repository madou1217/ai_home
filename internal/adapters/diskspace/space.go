package diskspace

import "errors"

var ErrInsufficient = errors.New("insufficient_disk_headroom")

// Require is a conservative point-in-time admission check, not a reservation.
// Filesystem quotas and concurrent writers can still cause write failures.
func Require(path string, needed, headroom int64) error {
	if needed < 0 || headroom < 0 {
		return ErrInsufficient
	}
	free, e := available(path)
	if e != nil {
		return e
	}
	if uint64(headroom) > free || uint64(needed) > free-uint64(headroom) {
		return ErrInsufficient
	}
	return nil
}

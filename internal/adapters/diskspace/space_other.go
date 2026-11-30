//go:build !darwin && !linux && !windows

package diskspace

func available(string) (uint64, error) { return 0, ErrInsufficient }

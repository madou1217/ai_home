//go:build !windows

package main

import (
	"errors"
	"os"
)

func publishNativeEnrollmentReceipt(temp, name string) error {
	// Create-only atomic namespace publication; never overwrite another
	// process's proposal. Remove the temporary hardlink before validation.
	if err := os.Link(temp, name); err != nil {
		return err
	}
	return os.Remove(temp)
}
func syncNativeEnrollmentReceipt(state, name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	d, err := os.Open(state)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

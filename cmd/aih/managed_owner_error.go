package main

import "errors"

// managedOwnerFailure carries an actual managed owner's final outcome through
// the root signal adapter. A handled interrupt must not hide this error. A nil
// outcome is not marked and keeps the CLI's conventional signal exit code.
type managedOwnerFailure struct{ cause error }

func (e *managedOwnerFailure) Error() string { return e.cause.Error() }
func (e *managedOwnerFailure) Unwrap() error { return e.cause }

func markManagedOwnerFailure(err error) error {
	if err == nil || isManagedOwnerFailure(err) {
		return err
	}
	return &managedOwnerFailure{cause: err}
}

func isManagedOwnerFailure(err error) bool {
	var outcome *managedOwnerFailure
	return errors.As(err, &outcome)
}

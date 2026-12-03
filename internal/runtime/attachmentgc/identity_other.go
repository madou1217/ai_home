//go:build !darwin && !linux && !windows

package attachmentgc

import "os"

func identity(*os.Root, string, os.FileInfo) (string, error) { return "", errChanged }

func removeEmptyDirectory(string) error { return errChanged }

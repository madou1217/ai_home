//go:build !darwin && !linux && !windows

package networkidentity

import "os"

func createPrivateArchiveFile(string) (*os.File, error) { return nil, errMetadataArchive }
func openArchiveReadHandle(string) (*os.File, error)    { return nil, errMetadataArchive }
func validateArchiveFileHandle(*os.File) error          { return errMetadataArchive }

func openArchiveSyncHandle(string) (*os.File, error) { return nil, errMetadataArchive }

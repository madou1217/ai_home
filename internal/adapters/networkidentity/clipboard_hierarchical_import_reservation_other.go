//go:build !darwin && !linux && !windows

package networkidentity

import "os"

// No downgrade to truncate/sparse files or no-op barriers. A matching private
// directory/allocator/barrier profile must be implemented and qualified first.
func openHierarchicalImportReservationFile(*os.File, string) (*os.File, error) {
	return nil, ErrClipboardHierarchicalImportReservationProfile
}
func allocateHierarchicalImportFile(*os.File, int64) (hierarchicalImportBacking, error) {
	return hierarchicalImportBacking{}, ErrClipboardHierarchicalImportReservationProfile
}
func inspectHierarchicalImportBacking(*os.File) (hierarchicalImportBacking, error) {
	return hierarchicalImportBacking{}, ErrClipboardHierarchicalImportReservationProfile
}
func syncHierarchicalImportFile(*os.File) error {
	return ErrClipboardHierarchicalImportReservationProfile
}
func syncHierarchicalImportDirectory(*os.File) error {
	return ErrClipboardHierarchicalImportReservationProfile
}

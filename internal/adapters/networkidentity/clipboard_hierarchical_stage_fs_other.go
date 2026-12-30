//go:build !darwin && !linux

package networkidentity

import "os"

// Publication must not silently inherit Unix durability/privacy claims on an
// unimplemented platform. Existing archive/runtime operations are unchanged.
func hierarchicalStageOpenDir(*os.File, []string, bool) (*os.File, error) {
	return nil, ErrClipboardHierarchicalStage
}
func hierarchicalStageOpenFile(*os.File, string, bool) (*os.File, error) {
	return nil, ErrClipboardHierarchicalStage
}
func hierarchicalStageCreateRoot(string) (*archiveDirectory, error) {
	return nil, ErrClipboardHierarchicalStage
}

//go:build !linux && !darwin && !windows

package remotefs

func InspectNativeStorage(root, state string) (NativeStorageProfile, error) {
	return NativeStorageProfile{}, ErrUnsupportedWritableStorage
}

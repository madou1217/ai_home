//go:build linux

package remotefs

func InspectNativeStorage(root, state string) (NativeStorageProfile, error) {
	g, err := newWriteMountGuard(root, state)
	if err != nil {
		return NativeStorageProfile{}, err
	}
	runtime := "linux"
	if g.wsl2 {
		runtime = "wsl2"
	}
	return NativeStorageProfile{Runtime: runtime, Backend: "native-linux", Filesystem: g.filesystem, MountID: g.mountID}, nil
}

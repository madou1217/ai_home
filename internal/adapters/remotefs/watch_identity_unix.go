//go:build !windows

package remotefs

func watchRootIdentity(w *Watch) (string, error) {
	return fileIdentity(w.rootInfo), nil
}

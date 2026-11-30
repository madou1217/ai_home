//go:build windows

package remotefs

func watchRootIdentity(w *Watch) (string, error) {
	r, err := openWinRoot(w.root)
	if err != nil {
		return "", err
	}
	defer r.close()
	return r.identity, nil
}

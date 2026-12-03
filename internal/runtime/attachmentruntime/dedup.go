package attachmentruntime

import (
	"crypto/sha256"
	"io"
	"os"
)

// A digest key identifies content, not a pathname. Recheck the cached
// materialization before returning it. Never delete or repair a replaced
// path in place: a provider may still hold a reference to it.
func matchesStoredImage(path string, img Image) bool {
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() != int64(img.Size()) {
		return false
	}
	f, err := openStoredImage(path)
	if err != nil {
		return false
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(before, opened) || opened.Size() != int64(img.Size()) {
		return false
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, int64(img.Size())+1))
	if err != nil || n != int64(img.Size()) {
		return false
	}
	var digest [sha256.Size]byte
	copy(digest[:], h.Sum(nil))
	if digest != img.SHA256() {
		return false
	}
	after, err := f.Stat()
	if err != nil || !os.SameFile(opened, after) || after.Size() != opened.Size() || !after.ModTime().Equal(opened.ModTime()) {
		return false
	}
	current, err := os.Lstat(path)
	return err == nil && current.Mode().IsRegular() && os.SameFile(after, current) && current.Size() == after.Size() && current.ModTime().Equal(after.ModTime())
}

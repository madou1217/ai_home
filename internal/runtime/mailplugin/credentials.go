package mailplugin

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/runtime/regularnativefile"
)

// A database-only export must not contain a reusable SMTP credential. Bind
// the public fields too, so editing a database cannot redirect a saved login.
type envelope struct {
	Revision int64  `json:"revision"`
	Sealed   []byte `json:"sealed"`
}

func (e envelope) aad() []byte {
	return []byte(appstate.KeyMailPlugin + ":" + strconv.FormatInt(e.Revision, 10))
}

func mailKey(path string, create bool) (cipher.AEAD, error) {
	dir := filepath.Join(filepath.Dir(path), "keys")
	if create {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, ErrUnavailable
		}
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, ErrUnavailable
	}
	file := filepath.Join(dir, "mail.key")
	if create {
		f, openErr := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if openErr == nil {
			var key [32]byte
			rand.Read(key[:])
			_, writeErr := f.Write(key[:])
			syncErr := f.Sync()
			closeErr := f.Close()
			if writeErr != nil || syncErr != nil || closeErr != nil {
				return nil, ErrUnavailable
			}
		} else if !errors.Is(openErr, os.ErrExist) {
			return nil, ErrUnavailable
		}
	}
	info, err = os.Lstat(file)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, ErrUnavailable
	}
	key, err := regularnativefile.ReadLimited(file, 32)
	if err != nil || len(key) != 32 {
		return nil, ErrUnavailable
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func sealSettings(path string, s settings) ([]byte, error) {
	key, err := mailKey(path, s.Revision == 1)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	e := envelope{Revision: s.Revision}
	e.Sealed = key.Seal(nil, nil, raw, e.aad())
	return json.Marshal(e)
}

func unsealSettings(path, raw string) (settings, error) {
	var e envelope
	if json.Unmarshal([]byte(raw), &e) != nil || e.Revision < 1 {
		return settings{}, ErrUnavailable
	}
	key, err := mailKey(path, false)
	if err != nil {
		return settings{}, ErrUnavailable
	}
	plain, err := key.Open(nil, nil, e.Sealed, e.aad())
	var s settings
	if err != nil || json.Unmarshal(plain, &s) != nil || s.Revision != e.Revision {
		return settings{}, ErrUnavailable
	}
	return s, nil
}

package wslhost

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"errors"
)

// The Windows CreateProcess command line is limited to 32767 UTF-16 units.
// Compress trusted embedded source, not user argv, and reserve space for the
// bridge executable, distribution and other arguments. No guest files or
// shell interpolation are needed, including for an interactive PTY.
func encodeGuestSource(source string) (string, error) {
	var buf bytes.Buffer
	writer, err := zlib.NewWriterLevel(&buf, zlib.BestCompression)
	if err != nil {
		return "", err
	}
	if _, err = writer.Write([]byte(source)); err != nil {
		_ = writer.Close()
		return "", err
	}
	if err = writer.Close(); err != nil {
		return "", err
	}
	script := "import base64,zlib;exec(compile(zlib.decompress(base64.b64decode('" + base64.StdEncoding.EncodeToString(buf.Bytes()) + "')), '<aih-guest>', 'exec'))"
	if len(script) > 24000 {
		return "", errors.New("embedded WSL supervisor exceeds command-line budget")
	}
	return script, nil
}

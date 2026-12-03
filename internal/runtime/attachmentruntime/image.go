// Package attachmentruntime owns shared attachment validation and private
// materialization. It does not inspect terminals, choose providers, or access
// the clipboard history database.
package attachmentruntime

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"

	_ "golang.org/x/image/webp"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/contracts/chatattachments"
)

var (
	ErrInvalidImage  = errors.New("attachment_image_invalid")
	ErrImageTooLarge = errors.New("attachment_image_size_exceeded")
	ErrSessionClosed = errors.New("attachment_session_closed")
)

// Image is validated content. Its bytes and metadata are private so a caller
// cannot construct an arbitrary file extension or bypass validation.
type Image struct {
	data   []byte
	mime   string
	ext    string
	width  int
	height int
	digest [sha256.Size]byte
}

func (i Image) Extension() string         { return i.ext }
func (i Image) MIME() string              { return i.mime }
func (i Image) Size() int                 { return len(i.data) }
func (i Image) Dimensions() (int, int)    { return i.width, i.height }
func (i Image) SHA256() [sha256.Size]byte { return i.digest }

// ValidateImage checks the canonical MIME, encoded size and decoded dimensions.
// DecodeConfig deliberately avoids allocating a full decoded image.
func ValidateImage(data []byte, declared string) (Image, error) {
	if len(data) == 0 {
		return Image{}, ErrInvalidImage
	}
	if len(data) > chatattachments.MaxImageBytes {
		return Image{}, ErrImageTooLarge
	}
	mime := strings.ToLower(strings.TrimSpace(declared))
	if mime == "image/jpg" {
		mime = "image/jpeg"
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return Image{}, ErrInvalidImage
	}
	if int64(cfg.Width) > int64(clipboard.MaxImagePixels)/int64(cfg.Height) {
		return Image{}, ErrImageTooLarge
	}
	var actual, ext string
	switch format {
	case "png":
		actual, ext = "image/png", "png"
	case "jpeg":
		actual, ext = "image/jpeg", "jpg"
	case "webp":
		actual, ext = "image/webp", "webp"
	case "gif":
		actual, ext = "image/gif", "gif"
	default:
		return Image{}, ErrInvalidImage
	}
	if mime != actual {
		return Image{}, ErrInvalidImage
	}
	// Own a snapshot of the validated bytes; the caller may reuse its buffer.
	data = bytes.Clone(data)
	return Image{data: data, mime: actual, ext: ext, width: cfg.Width, height: cfg.Height, digest: sha256.Sum256(data)}, nil
}

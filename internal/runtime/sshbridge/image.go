// Package sshbridge 实现 `aih ssh` 的客户端图像粘贴桥。
//
// 客户端从本机剪贴板读取图片，编码为 OSC 5379 帧写入 SSH tty；远端 aih PTY
// 解出图片并落盘后把路径注入当前会话。Go 侧只负责客户端与线协议。
package sshbridge

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/attachmentruntime"
)

// Image 是已校验的剪贴板图片。
type Image struct {
	ID       string
	Buffer   []byte
	MimeType string
	SHA256   string
	Bytes    int
}

var imageMimeByExtension = map[string]string{
	"png":  "image/png",
	"jpg":  "image/jpeg",
	"jpeg": "image/jpeg",
	"webp": "image/webp",
	"gif":  "image/gif",
	"bmp":  "image/bmp",
	"tif":  "image/tiff",
	"tiff": "image/tiff",
}

// NormalizeMimeType 归一化图片 MIME；未知类型返回空串。
func NormalizeMimeType(value string) string {
	mime := strings.ToLower(strings.TrimSpace(value))
	if mime == "image/jpg" {
		return "image/jpeg"
	}
	if mime == "image/tif" {
		return "image/tiff"
	}
	if mime == "public.tiff" || mime == "public.tif" || mime == "tiff" || mime == "tif" {
		return "image/tiff"
	}
	for _, known := range imageMimeByExtension {
		if mime == known {
			return mime
		}
	}
	return ""
}

// DetectImageType preserves the SSH wire-format helper and delegates signature detection.
func DetectImageType(buffer []byte) (extension, mimeType string, ok bool) {
	return attachmentruntime.DetectImageSignature(buffer)
}

// ValidateImage 校验大小/签名/声明 MIME，并返回摘要。
func ValidateImage(buffer []byte, declaredMime string, maxBytes int) (Image, error) {
	if len(buffer) == 0 {
		return Image{}, errors.New("ssh_clip_image_empty")
	}
	if maxBytes <= 0 {
		maxBytes = 16 * 1024 * 1024
	}
	if len(buffer) > maxBytes {
		return Image{}, errors.New("ssh_clip_image_too_large")
	}
	_, detectedMime, ok := DetectImageType(buffer)
	if !ok {
		return Image{}, errors.New("ssh_clip_image_unsupported")
	}
	if declared := NormalizeMimeType(declaredMime); declared != "" && declared != detectedMime {
		return Image{}, errors.New("ssh_clip_image_mime_mismatch")
	}
	sum := sha256.Sum256(buffer)
	return Image{Buffer: buffer, MimeType: detectedMime, SHA256: hex.EncodeToString(sum[:]), Bytes: len(buffer)}, nil
}

// ExtensionFromMimeType 返回落盘扩展名（不含点）。
func ExtensionFromMimeType(mimeType string) string {
	switch NormalizeMimeType(mimeType) {
	case "image/png":
		return "png"
	case "image/jpeg":
		return "jpg"
	case "image/webp":
		return "webp"
	case "image/gif":
		return "gif"
	case "image/bmp":
		return "bmp"
	case "image/tiff":
		return "tiff"
	default:
		return ""
	}
}

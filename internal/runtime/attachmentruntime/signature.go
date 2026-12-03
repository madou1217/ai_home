package attachmentruntime

// DetectImageSignature identifies supported transport image formats without
// decoding pixels. Consumers must use ValidateImage for chat attachment policy.
func DetectImageSignature(buffer []byte) (extension, mimeType string, ok bool) {
	if len(buffer) < 4 {
		return "", "", false
	}
	if len(buffer) >= 8 && buffer[0] == 0x89 && buffer[1] == 0x50 && buffer[2] == 0x4e && buffer[3] == 0x47 &&
		buffer[4] == 0x0d && buffer[5] == 0x0a && buffer[6] == 0x1a && buffer[7] == 0x0a {
		return "png", "image/png", true
	}
	if buffer[0] == 0xff && buffer[1] == 0xd8 && buffer[2] == 0xff {
		return "jpg", "image/jpeg", true
	}
	if len(buffer) >= 12 && string(buffer[0:4]) == "RIFF" && string(buffer[8:12]) == "WEBP" {
		return "webp", "image/webp", true
	}
	if len(buffer) >= 6 && (string(buffer[0:6]) == "GIF87a" || string(buffer[0:6]) == "GIF89a") {
		return "gif", "image/gif", true
	}
	if buffer[0] == 0x42 && buffer[1] == 0x4d {
		return "bmp", "image/bmp", true
	}
	if (buffer[0] == 0x49 && buffer[1] == 0x49 && buffer[2] == 0x2a && buffer[3] == 0x00) ||
		(buffer[0] == 0x4d && buffer[1] == 0x4d && buffer[2] == 0x00 && buffer[3] == 0x2a) {
		return "tiff", "image/tiff", true
	}
	return "", "", false
}

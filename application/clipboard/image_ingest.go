package clipboard

import "errors"

// A single decode provides the canonical identity, dHash and thumbnail. Keep
// only the small derived values between sync verification and persistence.
type imageMetadata struct {
	encodedSHA, pixelSHA, perceptual string
	width, height                    int
	thumbnail                        []byte
}

func (input IngestInput) analyzeImage(encodedSHA string) (*imageMetadata, error) {
	img, err := decodeBoundedImage(input.Data)
	if err != nil {
		return nil, err
	}
	meta := &imageMetadata{encodedSHA: encodedSHA, pixelSHA: canonicalImageSHA(img), perceptual: perceptualHash(img)}
	if len(input.Thumbnail) == 0 || input.Width == 0 || input.Height == 0 {
		if thumb, width, height, err := thumbnailFromImage(img); err == nil {
			meta.thumbnail, meta.width, meta.height = thumb, width, height
		}
	}
	return meta, nil
}

// VerifyImageSHA accepts legacy encoded-byte IDs and current RGB IDs. Reuse
// locally derived metadata on ingest; never trust a hash supplied by a peer.
func (input *IngestInput) VerifyImageSHA(want string) bool {
	input.verifiedImage = nil
	if len(input.Data) == 0 || len(input.Data) > MaxImageBytes {
		return false
	}
	raw := sha256Hex(input.Data)
	if raw == want {
		return true
	}
	meta, err := input.analyzeImage(raw)
	if err != nil || meta.pixelSHA != want {
		return false
	}
	input.verifiedImage = meta
	return true
}

func (input IngestInput) populateImage(item *Item) error {
	item.ByteSize = int64(len(input.Data))
	item.Width, item.Height, item.Thumbnail = input.Width, input.Height, input.Thumbnail
	raw := sha256Hex(input.Data)
	meta := input.verifiedImage
	if meta == nil || meta.encodedSHA != raw {
		var err error
		meta, err = input.analyzeImage(raw)
		if errors.Is(err, ErrItemTooLarge) {
			return err
		}
		if err != nil {
			// Preserve the encoded-byte identity for unsupported formats.
			item.SHA256 = raw
			return nil
		}
	}
	item.SHA256, item.PerceptualHash = meta.pixelSHA, meta.perceptual
	if item.Width == 0 {
		item.Width = meta.width
	}
	if item.Height == 0 {
		item.Height = meta.height
	}
	if len(item.Thumbnail) == 0 {
		item.Thumbnail = meta.thumbnail
	}
	return nil
}

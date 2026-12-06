package openaichatcompletionsapi

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"io"
	"time"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/inference"
)

const durableContinuityTTL = 24 * time.Hour

type durableThinkingBlock struct {
	Kind   inference.ReasoningKind
	Text   string
	Opaque string
}

func continuitySecret(scope []byte) [32]byte {
	h := sha256.New()
	h.Write([]byte("aih/thinking-continuity/encryption/v1\x00"))
	h.Write(scope)
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func encodeThinking(blocks []inference.ReasoningContent) ([]byte, error) {
	out := make([]durableThinkingBlock, 0, len(blocks))
	for _, b := range blocks {
		if !b.IsValid() {
			return nil, errContinuityInvalid
		}
		item := durableThinkingBlock{Kind: b.ReasoningKind(), Text: b.Text()}
		switch item.Kind {
		case inference.ReasoningSummary:
		case inference.ReasoningThinking:
			item.Opaque = b.Signature()
		case inference.ReasoningRedacted:
			item.Opaque = b.RedactedData()
		default:
			return nil, errContinuityInvalid
		}
		out = append(out, item)
	}
	return json.Marshal(out)
}

func decodeThinking(data []byte) ([]inference.ReasoningContent, error) {
	var items []durableThinkingBlock
	if err := json.Unmarshal(data, &items); err != nil || len(items) > 128 {
		return nil, errContinuityInvalid
	}
	out := make([]inference.ReasoningContent, 0, len(items))
	for _, item := range items {
		var b inference.ReasoningContent
		var err error
		switch item.Kind {
		case inference.ReasoningSummary:
			if item.Opaque != "" {
				return nil, errContinuityInvalid
			}
			b, err = inference.NewReasoningSummaryContent(item.Text)
		case inference.ReasoningThinking:
			b, err = inference.NewThinkingContent(item.Text, item.Opaque)
		case inference.ReasoningRedacted:
			if item.Text != "" {
				return nil, errContinuityInvalid
			}
			b, err = inference.NewRedactedReasoningContent(item.Opaque)
		default:
			return nil, errContinuityInvalid
		}
		if err != nil {
			return nil, errContinuityInvalid
		}
		out = append(out, b)
	}
	return out, nil
}

func thinkingDigest(secret [32]byte, data []byte) [32]byte {
	h := hmac.New(sha256.New, secret[:])
	h.Write([]byte("aih/thinking-continuity/digest/v1\x00"))
	h.Write(data)
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}
func thinkingAEAD(secret [32]byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(secret[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
func (c *thinkingContinuity) durableLookup(ctx context.Context, key, secret [32]byte) ([]inference.ReasoningContent, bool) {
	row, ok, err := c.store.ReadThinkingContinuity(ctx, key, time.Now().UnixMilli())
	if err != nil || !ok {
		return nil, false
	}
	aead, err := thinkingAEAD(secret)
	if err != nil || len(row.Ciphertext) < aead.NonceSize() {
		return nil, false
	}
	n := aead.NonceSize()
	data, err := aead.Open(nil, row.Ciphertext[:n], row.Ciphertext[n:], key[:])
	if err != nil || thinkingDigest(secret, data) != row.Digest {
		return nil, false
	}
	blocks, err := decodeThinking(data)
	return blocks, err == nil
}
func (c *thinkingContinuity) durablePut(ctx context.Context, key, secret [32]byte, blocks []inference.ReasoningContent) error {
	data, err := encodeThinking(blocks)
	if err != nil {
		return err
	}
	aead, err := thinkingAEAD(secret)
	if err != nil {
		return err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	now := time.Now()
	row := inferencegateway.ThinkingContinuityRecord{Key: key, Digest: thinkingDigest(secret, data), Ciphertext: aead.Seal(nonce, nonce, data, key[:]), ExpiresMS: now.Add(durableContinuityTTL).UnixMilli()}
	if len(row.Ciphertext) > 1024*1024 {
		return errContinuityInvalid
	}
	return c.store.WriteThinkingContinuity(ctx, row, now.UnixMilli())
}

// putCheckpoint persists a verified empty-thinking compaction anchor without
// overwriting an existing non-empty signed reasoning record.
func (c *thinkingContinuity) putCheckpoint(ctx context.Context, key, secret [32]byte) error {
	if c.store == nil {
		return errContinuityDegraded
	}
	if existing, found := c.durableLookup(ctx, key, secret); found {
		if len(existing) != 0 {
			return errContinuityDegraded
		}
		return nil
	}
	if err := c.durablePut(ctx, key, secret, nil); err != nil {
		return err
	}
	verified, ok := c.durableLookup(ctx, key, secret)
	if !ok || len(verified) != 0 {
		return errContinuityDegraded
	}
	return nil
}
func (c *thinkingContinuity) durableTouch(ctx context.Context, secret [32]byte, keys map[[32]byte][]inference.ReasoningContent) bool {
	digests := make(map[[32]byte][32]byte, len(keys))
	for k, blocks := range keys {
		data, err := encodeThinking(blocks)
		if err != nil {
			return false
		}
		digests[k] = thinkingDigest(secret, data)
	}
	now := time.Now()
	ok, err := c.store.RenewThinkingContinuity(ctx, digests, now.UnixMilli(), now.Add(durableContinuityTTL).UnixMilli())
	return err == nil && ok
}

package attachmentruntime

import "bytes"

// PasteGestureKind classifies an explicit user image-paste gesture observed on
// the interactive terminal stream.
type PasteGestureKind uint8

const (
	PasteGestureNone PasteGestureKind = iota
	// PasteGestureStandalone is a self-contained gesture outside any open paste
	// (Ctrl+V, Alt+V when enabled, or a single-chunk empty bracketed paste).
	PasteGestureStandalone
	// PasteGestureSplitEmptyPasteEnd is the closing "\x1b[201~" of an empty
	// bracketed paste whose opening "\x1b[200~" arrived in an earlier PTY read
	// and was already forwarded to the child.
	PasteGestureSplitEmptyPasteEnd
)

// PasteGestureTracker preserves bracketed text paste boundaries even when
// terminal input is fragmented. Only a standalone explicit image gesture
// outside an existing paste (or an empty bracketed paste split across reads)
// may cause a clipboard read.
type PasteGestureTracker struct {
	inPaste         bool
	pasteHasContent bool
	match           int
	closing         bool
}

func (b *PasteGestureTracker) Observe(p []byte, allowAlt bool) bool {
	return b.ObserveGesture(p, allowAlt) == PasteGestureStandalone
}

func (b *PasteGestureTracker) ObserveGesture(p []byte, allowAlt bool) PasteGestureKind {
	kind := PasteGestureNone
	switch {
	case !b.inPaste && b.match == 0 &&
		(IsCtrlVClipboardTrigger(p) || (allowAlt && IsAltVClipboardTrigger(p)) || bytes.Equal(p, []byte(bracketedPasteStart+bracketedPasteEnd))):
		kind = PasteGestureStandalone
	case b.inPaste && !b.pasteHasContent && b.match == 0 && bytes.Equal(p, []byte(bracketedPasteEnd)):
		kind = PasteGestureSplitEmptyPasteEnd
	}
	b.trackPaste(p)
	return kind
}

// Track bracketed-paste boundaries even when their escape sequences straddle
// input reads. This does not buffer or delay any of the original bytes.
func (b *PasteGestureTracker) trackPaste(p []byte) {
	for _, c := range p {
		switch b.match {
		case 0:
			if c == 0x1b {
				b.match = 1
			} else if b.inPaste {
				b.pasteHasContent = true
			}
		case 1, 2, 3:
			if c == bracketedPasteStart[b.match] {
				b.match++
			} else {
				if b.inPaste {
					b.pasteHasContent = true
				}
				if c == 0x1b {
					b.match = 1
				} else {
					b.match = 0
				}
			}
		case 4:
			if c == '0' || c == '1' {
				b.closing = c == '1'
				b.match = 5
			} else {
				if b.inPaste {
					b.pasteHasContent = true
				}
				if c == 0x1b {
					b.match = 1
				} else {
					b.match = 0
				}
			}
		case 5:
			if c == '~' {
				nextInPaste := !b.closing
				if !b.inPaste && nextInPaste {
					b.pasteHasContent = false
				} else if b.inPaste && !nextInPaste {
					b.pasteHasContent = false
				} else if b.inPaste {
					b.pasteHasContent = true
				}
				b.inPaste = nextInPaste
			} else if b.inPaste {
				b.pasteHasContent = true
			}
			b.match = 0
			if c == 0x1b {
				b.match = 1
			}
		}
	}
}

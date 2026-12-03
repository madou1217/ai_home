package attachmentruntime

import "bytes"

// PasteGestureTracker preserves bracketed text paste boundaries even when
// terminal input is fragmented. Only a standalone explicit image gesture
// outside an existing paste may cause a clipboard read.
type PasteGestureTracker struct {
	inPaste bool
	match   int
	closing bool
}

func (b *PasteGestureTracker) Observe(p []byte, allowAlt bool) bool {
	gesture := !b.inPaste && b.match == 0 &&
		(IsCtrlVClipboardTrigger(p) || (allowAlt && IsAltVClipboardTrigger(p)) || bytes.Equal(p, []byte(bracketedPasteStart+bracketedPasteEnd)))
	b.trackPaste(p)
	return gesture
}

// Track bracketed-paste boundaries even when their escape sequences straddle
// input reads. This does not buffer or delay any of the original bytes.
func (b *PasteGestureTracker) trackPaste(p []byte) {
	for _, c := range p {
		switch b.match {
		case 0:
			if c == 0x1b {
				b.match = 1
			}
		case 1, 2, 3:
			if c == bracketedPasteStart[b.match] {
				b.match++
			} else if c == 0x1b {
				b.match = 1
			} else {
				b.match = 0
			}
		case 4:
			if c == '0' || c == '1' {
				b.closing = c == '1'
				b.match = 5
			} else if c == 0x1b {
				b.match = 1
			} else {
				b.match = 0
			}
		case 5:
			if c == '~' {
				b.inPaste = !b.closing
			}
			b.match = 0
			if c == 0x1b {
				b.match = 1
			}
		}
	}
}

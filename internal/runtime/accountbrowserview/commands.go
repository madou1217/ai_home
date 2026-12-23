package accountbrowserview

import (
	"math"
	"strings"
)

func validCommand(c Command) bool {
	if len(c.URL) > 8192 || len(c.Text) > 4096 {
		return false
	}
	switch c.Type {
	case "start", "close":
		return validDimensions(c.Width, c.Height, true)
	case "resize":
		return validDimensions(c.Width, c.Height, false)
	case "import":
		if !validDimensions(c.Width, c.Height, true) {
			return false
		}
		if c.ImportBrowser == "" || c.ImportProfile == "" {
			return false
		}
		if c.URL != "" {
			if _, err := validateNavigateURL(c.URL); err != nil {
				return false
			}
		}
		return true
	case "navigate":
		_, err := validateNavigateURL(c.URL)
		return err == nil
	case "text":
		return c.Text != "" && !strings.ContainsRune(c.Text, 0)
	case "key":
		switch c.Key {
		case "Enter", "Tab", "Backspace", "Delete", "Escape", "ArrowLeft", "ArrowRight", "ArrowDown", "ArrowUp", "Home", "End", "PageUp", "PageDown", "back", "forward", "reload":
			return true
		}
	case "pointer":
		return finite(c.X) && finite(c.Y) && c.X >= 0 && c.X <= 1 && c.Y >= 0 && c.Y <= 1 && (c.Button == 0 || c.Button == 2)
	case "scroll":
		return finite(c.DeltaX) && finite(c.DeltaY) && math.Abs(c.DeltaX) <= 2000 && math.Abs(c.DeltaY) <= 2000
	}
	return false
}

// validDimensions keeps a resize/start viewport usable without allowing a
// client to request an enormous capture surface. Zero means "use the default"
// only where allowDefault is true (legacy start commands).
func validDimensions(width, height int, allowDefault bool) bool {
	if width == 0 && height == 0 {
		return allowDefault
	}
	return width >= 320 && width <= 2560 && height >= 240 && height <= 1600
}
func finite(n float64) bool { return !math.IsNaN(n) && !math.IsInf(n, 0) }

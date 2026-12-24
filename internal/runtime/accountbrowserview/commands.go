package accountbrowserview

import (
	"math"
	"strings"
)

const (
	maxMouseButton      = 4
	maxMouseButtons     = 31
	maxMouseClickCount  = 3
	maxInputModifiers   = 15
	maxInputWheelDelta  = 2000
	maxInputTouchPoints = 10
	maxInputTouchID     = 65535
	maxInputTouchRadius = 500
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
	case "mouse", "touch":
		return ValidInputCommand(c)
	}
	return false
}

// ValidInputCommand validates Input protocol v2 mouse/touch events. The HTTP
// transport calls it before enqueueing, and the runtime calls it again before
// translating a command into DevTools input; both sides must share the exact
// same field and range rules.
func ValidInputCommand(c Command) bool {
	if c.URL != "" || c.Text != "" || c.Key != "" || c.Width != 0 || c.Height != 0 ||
		c.ImportBrowser != "" || c.ImportProfile != "" || c.ImportDomain != "" ||
		!finite(c.X) || !finite(c.Y) || !finite(c.DeltaX) || !finite(c.DeltaY) {
		return false
	}
	if c.Modifiers < 0 || c.Modifiers > maxInputModifiers {
		return false
	}
	switch c.Type {
	case "mouse":
		return validMouseCommand(c)
	case "touch":
		return validTouchCommand(c)
	default:
		return false
	}
}

func validMouseCommand(c Command) bool {
	if !unit(c.X) || !unit(c.Y) || len(c.Touches) != 0 {
		return false
	}
	if c.Button < 0 || c.Button > maxMouseButton || c.Buttons < 0 || c.Buttons > maxMouseButtons ||
		c.ClickCount < 0 || c.ClickCount > maxMouseClickCount {
		return false
	}
	switch c.Action {
	case "move":
		return c.Button == 0 && c.ClickCount == 0 && c.DeltaX == 0 && c.DeltaY == 0
	case "down", "up":
		return c.DeltaX == 0 && c.DeltaY == 0
	case "wheel":
		return c.Button == 0 && c.ClickCount == 0 && math.Abs(c.DeltaX) <= maxInputWheelDelta && math.Abs(c.DeltaY) <= maxInputWheelDelta
	default:
		return false
	}
}

func validTouchCommand(c Command) bool {
	if c.X != 0 || c.Y != 0 || c.DeltaX != 0 || c.DeltaY != 0 || c.Button != 0 || c.Buttons != 0 || c.ClickCount != 0 {
		return false
	}
	switch c.Action {
	case "start", "move":
		if len(c.Touches) == 0 || len(c.Touches) > maxInputTouchPoints {
			return false
		}
		seen := make(map[int]struct{}, len(c.Touches))
		for _, touch := range c.Touches {
			if touch.ID < 0 || touch.ID > maxInputTouchID || !unit(touch.X) || !unit(touch.Y) {
				return false
			}
			if _, duplicate := seen[touch.ID]; duplicate {
				return false
			}
			seen[touch.ID] = struct{}{}
			if !finite(touch.RadiusX) || !finite(touch.RadiusY) || touch.RadiusX < 0 || touch.RadiusX > maxInputTouchRadius ||
				touch.RadiusY < 0 || touch.RadiusY > maxInputTouchRadius ||
				!finite(touch.RotationAngle) || touch.RotationAngle < 0 || touch.RotationAngle > 360 ||
				!finite(touch.Force) || touch.Force < 0 || touch.Force > 1 {
				return false
			}
		}
		return true
	case "end", "cancel":
		return len(c.Touches) == 0
	default:
		return false
	}
}

func unit(v float64) bool {
	return finite(v) && v >= 0 && v <= 1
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

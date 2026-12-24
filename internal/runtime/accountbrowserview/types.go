// Package accountbrowserview bridges a task-owned ordinary stable browser
// window to one user-controlled surface. It does not provide account isolation.
package accountbrowserview

import (
	"context"
	"encoding/json"
	"errors"
)

var ErrBusy = errors.New("browser_surface_already_controlled")
var ErrUnsupported = errors.New("browser_surface_platform_unsupported")
var ErrImportBusy = errors.New("browser_import_busy")

type Options struct{ AIHomeDir string }

// TouchPoint is one active contact in an Input protocol v2 touch command.
// Coordinates are viewport-normalized so they remain valid across resizes.
type TouchPoint struct {
	ID            int     `json:"id"`
	X             float64 `json:"x"`
	Y             float64 `json:"y"`
	RadiusX       float64 `json:"radiusX,omitempty"`
	RadiusY       float64 `json:"radiusY,omitempty"`
	RotationAngle float64 `json:"rotationAngle,omitempty"`
	Force         float64 `json:"force,omitempty"`
}

type Command struct {
	Frame  int64   `json:"frame,omitempty"`
	Type   string  `json:"type"`
	URL    string  `json:"url,omitempty"`
	Text   string  `json:"text,omitempty"`
	Key    string  `json:"key,omitempty"`
	X      float64 `json:"x,omitempty"`
	Y      float64 `json:"y,omitempty"`
	DeltaX float64 `json:"deltaX,omitempty"`
	DeltaY float64 `json:"deltaY,omitempty"`
	Button int     `json:"button,omitempty"`
	// Width/Height size the browser viewport for start and resize commands.
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
	// Import* select a local browser profile for an in-session import.
	ImportBrowser string `json:"importBrowser,omitempty"`
	ImportProfile string `json:"importProfile,omitempty"`
	ImportDomain  string `json:"importDomain,omitempty"`
	// Input protocol v2 events. Mouse uses Action move/down/up/wheel and
	// Button/Buttons/ClickCount/Modifiers; touch uses Action start/move/end/
	// cancel and Touches. Coordinates stay viewport-normalized.
	Action     string       `json:"action,omitempty"`
	Buttons    int          `json:"buttons,omitempty"`
	ClickCount int          `json:"clickCount,omitempty"`
	Modifiers  int          `json:"modifiers,omitempty"`
	Touches    []TouchPoint `json:"touches,omitempty"`
}
type Event struct {
	Frame    int64  `json:"frame,omitempty"`
	Type     string `json:"type"`
	Data     string `json:"data,omitempty"`
	Error    string `json:"error,omitempty"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	Imported int    `json:"imported,omitempty"`
	Skipped  int    `json:"skipped,omitempty"`
}

// Transport keeps authorization and WebSocket mechanics outside runtime.
type Transport interface {
	Receive(context.Context) (Command, error)
	Send(context.Context, Event) error
}

func decodeEvent(raw []byte) (Event, error) {
	var e Event
	err := json.Unmarshal(raw, &e)
	return e, err
}

// Package porcelain contains the shared, offline AIH Launch renderer.
package porcelain

import "embed"

// Files is the single source of truth for desktop launcher HTML and licensed fonts.
//
//go:embed index.html app-icon.png fonts/*.ttf fonts/*-OFL.txt
var Files embed.FS

var Paths = []string{
	"index.html", "app-icon.png", "fonts/Inter.ttf", "fonts/NotoSansSC.ttf",
	"fonts/Inter-OFL.txt", "fonts/NotoSansSC-OFL.txt",
}

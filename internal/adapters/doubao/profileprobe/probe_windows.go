//go:build windows

package profileprobe

import "context"

func probeViaPTY(context.Context, string, string) string {
	return ""
}

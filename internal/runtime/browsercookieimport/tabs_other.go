//go:build !darwin

package browsercookieimport

import "context"

func tabs(context.Context, string) ([]Tab, error) {
	return nil, ErrTabsUnavailable
}

//go:build !darwin

package browsercookieimport

import "context"

func sources() ([]Source, bool, string) {
	return nil, false, "browser_cookie_import_platform_unavailable"
}

func read(context.Context, string, string, string) ([]Cookie, Stats, error) {
	return nil, Stats{}, ErrUnsupported
}

func readFile(context.Context, string, string, string) ([]Cookie, Stats, error) {
	return nil, Stats{}, ErrUnsupported
}

func copyProfilesViaTerminal(context.Context, string) ([]string, func(), error) {
	return nil, nil, ErrUnsupported
}

//go:build !go1.27 || !goexperiment.jsonv2

package chatruntime

// The module also builds with Go 1.26 and with JSON v2 disabled.
func decodeToolOwner(data []byte) (kind, id, callID string) {
	return decodeLegacyToolOwner(data)
}

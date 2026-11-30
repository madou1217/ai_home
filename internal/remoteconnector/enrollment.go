package remoteconnector

import "encoding/base64"

// ValidEnrollmentToken requires the canonical 256-bit client-generated
// reconnect secret. A legacy one-time enrollment code is not a proposal.
func ValidEnrollmentToken(token string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	return err == nil && len(raw) == 32 && base64.RawURLEncoding.EncodeToString(raw) == token
}

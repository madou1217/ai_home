package sshremote

import "golang.org/x/crypto/ssh"

// PreferredHostKeyAlgorithms matches AIH's established ED25519-first pinning
// order, avoiding a false mismatch when a server offers several host keys.
func PreferredHostKeyAlgorithms() []string {
	return []string{
		ssh.KeyAlgoED25519,
		ssh.KeyAlgoRSASHA512,
		ssh.KeyAlgoRSASHA256,
		ssh.KeyAlgoRSA,
		ssh.KeyAlgoECDSA256,
		ssh.KeyAlgoECDSA384,
		ssh.KeyAlgoECDSA521,
	}
}

// WithHostKeyPolicy applies the same AIH host-key callback and algorithm order
// to a target and every jump host, without replacing an explicit caller policy.
func WithHostKeyPolicy(config Config, callback ssh.HostKeyCallback) Config {
	if callback != nil && config.HostKeyCallback == nil {
		config.HostKeyCallback = callback
		if len(config.HostKeyAlgorithms) == 0 {
			config.HostKeyAlgorithms = PreferredHostKeyAlgorithms()
		}
	}
	if config.Jump != nil {
		jump := WithHostKeyPolicy(*config.Jump, callback)
		config.Jump = &jump
	}
	return config
}

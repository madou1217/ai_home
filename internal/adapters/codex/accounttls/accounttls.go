// Package accounttls 为每个账号分配一个稳定的 Go TLS ClientHello 档位。
//
// 不是换 TLS 实现（Go 仍用 crypto/tls），而是改变 TLS 版本、cipher suite
// 顺序与曲线顺序，使每个账号的 ClientHello/JA3 不同；HTTP/2 与账号出口不变。
package accounttls

import "crypto/tls"

// Names 是档位名称，顺序即索引；前端用同一套 FNV 规则展示。
var Names = []string{"tls12-a", "tls13", "tls12-b"}

var cipherA = []uint16{
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
	tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
}

var cipherB = []uint16{
	tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
	tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
	tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
}

// Index 返回账号对应的档位；空账号返回 -1（沿用默认传输）。
func Index(accountRef string) int {
	if accountRef == "" {
		return -1
	}
	hash := uint32(2166136261)
	for index := 0; index < len(accountRef); index++ {
		hash ^= uint32(accountRef[index])
		hash *= 16777619
	}
	return int(hash % uint32(len(Names)))
}

// Config 返回档位对应的 TLS 配置；越界返回 nil。
func Config(index int) *tls.Config {
	switch index {
	case 0:
		return &tls.Config{
			MinVersion:       tls.VersionTLS12,
			CipherSuites:     cipherA,
			CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256, tls.CurveP384},
		}
	case 1:
		return &tls.Config{
			MinVersion:       tls.VersionTLS13,
			MaxVersion:       tls.VersionTLS13,
			CurvePreferences: []tls.CurveID{tls.CurveP256, tls.X25519, tls.CurveP384},
		}
	case 2:
		return &tls.Config{
			MinVersion:       tls.VersionTLS12,
			CipherSuites:     cipherB,
			CurvePreferences: []tls.CurveID{tls.CurveP384, tls.X25519, tls.CurveP256},
		}
	default:
		return nil
	}
}

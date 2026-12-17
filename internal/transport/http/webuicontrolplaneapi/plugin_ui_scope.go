package webuicontrolplaneapi

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
)

const pluginCallerScopeHeader = "X-Aih-Plugin-Caller-Scope"

func isPluginUIPath(path string) bool {
	return path == "/v1/management/webui/plugins/ui" || path == "/v0/webui/plugins/ui"
}

// Keep the MAC key in the entry proxy only. A proxy restart invalidates old
// handles, and the downstream server cannot use the digest to guess entry keys.
type pluginScopeKey [sha256.Size]byte

func newPluginScopeKey() (key pluginScopeKey) {
	rand.Read(key[:])
	return key
}

// The management gate has authenticated the incoming Bearer. Bind that
// principal *before* Rewrite substitutes the profile credential, using the
// exact same parsed endpoint (including its escaped base path) as SetURL.
func (proxy *RemoteProxy) bindPluginCaller(r *http.Request, serverID string, target *url.URL, self bool) *http.Request {
	mac := hmac.New(sha256.New, proxy.pluginKey[:])
	_ = json.NewEncoder(mac).Encode([]string{
		"aih-plugin-ui-v1", target.String(), serverID, r.Host, r.Header.Get("Origin"),
		r.Header.Get("Authorization"), r.Header.Get("X-Management-Key"),
	})

	// The UI protocol only carries a JSON body. Never forward browser cookies,
	// auxiliary credentials, untrusted scope/Connection headers or query data.
	bound := r.Clone(r.Context())
	bound.URL.RawQuery = ""
	bound.Trailer = nil
	bound.Header = make(http.Header)
	for _, name := range []string{"Content-Type", "Content-Encoding", "Origin", "Accept", "Accept-Encoding"} {
		if value := r.Header.Get(name); value != "" {
			bound.Header.Set(name, value)
		}
	}
	if self {
		// The self-target shortcut runs the local management authorizer again.
		bound.Header.Set("Authorization", r.Header.Get("Authorization"))
	}
	bound.Header.Set(pluginCallerScopeHeader, hex.EncodeToString(mac.Sum(nil)))
	return bound
}

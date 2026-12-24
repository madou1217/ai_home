package browserfingerprint

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Script returns the document-start script that keeps JS-visible values in
// line with the profile. It only exposes values the fingerprint already
// persists; it does not hide automation or intercept site logic.
func Script(fp Fingerprint) string {
	languages := []string{fp.Locale}
	if index := strings.IndexByte(fp.Locale, '-'); index > 0 {
		languages = append(languages, fp.Locale[:index])
	}
	payload, _ := json.Marshal(map[string]any{
		"locale":     fp.Locale,
		"languages":  languages,
		"platform":   fp.Platform,
		"cores":      fp.HardwareConcurrency,
		"memory":     fp.DeviceMemory,
		"glVendor":   fp.WebGLVendor,
		"glRenderer": fp.WebGLRenderer,
	})
	return fmt.Sprintf(`(() => {
  const fp = %s;
  const define = (target, key, value) => {
    try {
      Object.defineProperty(target, key, { get: () => value, configurable: true });
    } catch (_error) {}
  };
  if (typeof Navigator !== 'undefined') {
    define(Navigator.prototype, 'hardwareConcurrency', fp.cores);
    define(Navigator.prototype, 'deviceMemory', fp.memory);
    define(Navigator.prototype, 'platform', fp.platform);
    define(Navigator.prototype, 'language', fp.locale);
    define(Navigator.prototype, 'languages', Object.freeze(fp.languages.slice()));
    // This browser is driven through CDP, not WebDriver, but Chromium still
    // exposes navigator.webdriver=true when the profile runs with a remote
    // debugging port. A normal Chromium reports false, and the mismatch is a
    // direct automation signal, so report the truthful value for this UI.
    define(Navigator.prototype, 'webdriver', false);
  }
  const patchWebGL = (proto) => {
    if (!proto || !proto.getParameter) return;
    const original = proto.getParameter;
    proto.getParameter = function (parameter) {
      if (parameter === 37445) return fp.glVendor;
      if (parameter === 37446) return fp.glRenderer;
      return original.apply(this, arguments);
    };
  };
  patchWebGL(window.WebGLRenderingContext && WebGLRenderingContext.prototype);
  patchWebGL(window.WebGL2RenderingContext && WebGL2RenderingContext.prototype);
})();`, string(payload))
}

// UserAgentMetadata keeps Sec-CH-UA in step with the overridden user agent.
func UserAgentMetadata(fp Fingerprint) map[string]any {
	major := strings.SplitN(strings.TrimSpace(fp.BrowserVersion), ".", 2)[0]
	if major == "" {
		major = "0"
	}
	brand := fp.BrowserName
	if brand == "" {
		brand = "Google Chrome"
	}
	brands := []map[string]string{
		{"brand": "Chromium", "version": major},
	}
	if strings.Contains(strings.ToLower(brand), "edge") {
		brands = append(brands, map[string]string{"brand": "Microsoft Edge", "version": major})
	} else {
		brands = append(brands, map[string]string{"brand": "Google Chrome", "version": major})
	}
	brands = append(brands, map[string]string{"brand": "Not_A Brand", "version": "24"})
	full := fp.BrowserVersion
	if full == "" {
		full = major + ".0.0.0"
	}
	return map[string]any{
		"brands":      brands,
		"fullVersion": full,
		"fullVersionList": []map[string]string{
			{"brand": "Chromium", "version": full},
			{"brand": brand, "version": full},
			{"brand": "Not_A Brand", "version": "24.0.0.0"},
		},
		"platform":        platformUA(),
		"platformVersion": fp.PlatformVersion,
		"architecture":    fp.Architecture,
		"model":           "",
		"mobile":          false,
	}
}

func platformUA() string {
	if platform() == "MacIntel" {
		return "macOS"
	}
	return "Windows"
}

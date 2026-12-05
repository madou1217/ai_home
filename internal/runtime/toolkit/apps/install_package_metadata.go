package apps

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Distribution methods are based on the publisher's registry package and an
// audited CLI bin, not a guess from the application's name or installed tools.
// Yarn Classic, pnpm and Bun all consume this same npm package.
var registryCLIBins = map[string]string{
	"@openai/codex": "codex", "@anthropic-ai/claude-code": "claude", "@google/gemini-cli": "gemini",
	"cline": "cline", "@deepseek-ai/dsh": "dsh", "@earendil-works/pi-coding-agent": "pi",
	"@opencode/cli": "opencode", "@moonshot-ai/kimi-code": "kimi", "@tencent-ai/codebuddy-code": "codebuddy", "@qoder-ai/qodercli": "qodercli",
}

func registryInstallPackage(provider, platform, arch string) string {
	spec := getInstaller(provider)
	if spec == nil || spec.CLI == nil {
		return ""
	}
	pkg := spec.CLI.Pkg
	if provider == "claude" {
		pkg = "@anthropic-ai/claude-code"
	}
	if registryCLIBins[pkg] == "" {
		return ""
	}
	switch platform {
	case platformMacOS, platformWindows, platformLinux:
	default:
		return ""
	}
	switch arch {
	case "x64", "arm64":
		return pkg
	}
	return ""
}

type sourcePackageMetadata struct {
	Package, Method, URL string
}

func sourcePackageFor(provider, kind string, plan LifecyclePlan, opts Options) sourcePackageMetadata {
	method := installMethodForPlan(plan)
	switch method {
	case "npm", "yarn", "pnpm", "bun":
		if kind == "cli" {
			pkg := registryInstallPackage(provider, resolvePlatform(opts), resolveArch(opts))
			if pkg != "" {
				return sourcePackageMetadata{pkg, "npm", NPMRegistry + "/" + pkg + "/latest"}
			}
		}
	case "brew":
		src := inferVersionSourceFromPlan(plan)
		if src != nil {
			if src.Type == "homebrew_cask" {
				return sourcePackageMetadata{src.Cask, "cask", "https://formulae.brew.sh/api/cask/" + src.Cask + ".json"}
			}
			if src.Type == "homebrew_formula" {
				u := ""
				if !strings.Contains(src.PackageName, "/") {
					u = "https://formulae.brew.sh/api/formula/" + src.PackageName + ".json"
				}
				return sourcePackageMetadata{src.PackageName, "formula", u}
			}
		}
	case "winget", "msstore":
		for i, arg := range plan.Args {
			if arg != "--id" || i+1 >= len(plan.Args) {
				continue
			}
			id := plan.Args[i+1]
			u := ""
			if method == "winget" && len(id) > 0 {
				u = "https://api.github.com/repos/microsoft/winget-pkgs/contents/manifests/" + strings.ToLower(id[:1]) + "/" + strings.ReplaceAll(id, ".", "/")
			}
			return sourcePackageMetadata{id, method, u}
		}
	case "scoop", "choco":
		if len(plan.Args) > 1 {
			pkg := plan.Args[1]
			u := ""
			if bucket, name, ok := strings.Cut(pkg, "/"); method == "scoop" && ok {
				repo := map[string]string{"main": "Main", "extras": "Extras"}[bucket]
				if repo != "" {
					u = "https://raw.githubusercontent.com/ScoopInstaller/" + repo + "/master/bucket/" + name + ".json"
				}
			}
			if method == "choco" {
				// Chocolatey requires RFC 3986 spaces in its OData filter.
				query := url.Values{"$filter": {"Id eq '" + pkg + "' and IsLatestVersion eq true"}}.Encode()
				u = "https://community.chocolatey.org/api/v2/Packages()?" + strings.ReplaceAll(query, "+", "%20")
			}
			return sourcePackageMetadata{pkg, method, u}
		}
	case "official":
		if provider == "codex" && kind == "cli" {
			_, triple, _ := codexTarget(opts)
			if triple != "" {
				return sourcePackageMetadata{"codex-package-" + triple, "codex-release", "https://api.github.com/repos/openai/codex/releases/latest"}
			}
		}
	}
	return sourcePackageMetadata{}
}

type packageVersionEntry struct {
	version string
	expires time.Time
	ready   chan struct{}
}

var sourcePackageVersions = struct {
	sync.Mutex
	entries map[string]*packageVersionEntry
}{entries: map[string]*packageVersionEntry{}}

// This query is called only for an explicit source detail view. Discovery,
// launch, install planning and activation remain usable offline. A single
// lookup for @openai/codex serves all four registry clients.
func installMethodPackage(ctx context.Context, provider, kind string, plan LifecyclePlan, opts Options) (pkg, version string) {
	facts := sourcePackageFor(provider, kind, plan, opts)
	defer func() {
		if version == "" && facts.Method == "scoop" && facts.Package == "main/codex" {
			version = localScoopCodexVersion(opts)
		}
	}()
	if facts.URL == "" {
		return facts.Package, ""
	}
	key := facts.URL + "#" + resolvePlatform(opts) + "-" + resolveArch(opts)
	now := time.Now()
	sourcePackageVersions.Lock()
	if hit := sourcePackageVersions.entries[key]; hit != nil && (hit.ready != nil || now.Before(hit.expires)) {
		wait := hit.ready
		version := hit.version
		sourcePackageVersions.Unlock()
		if wait != nil {
			select {
			case <-ctx.Done():
				return facts.Package, ""
			case <-wait:
				version = hit.version
			}
		}
		return facts.Package, version
	}
	entry := &packageVersionEntry{ready: make(chan struct{})}
	sourcePackageVersions.entries[key] = entry
	sourcePackageVersions.Unlock()
	version = fetchSourcePackageVersion(ctx, facts, opts)
	sourcePackageVersions.Lock()
	entry.version = version
	ttl := 5 * time.Minute
	if version == "" {
		ttl = 20 * time.Second
	}
	entry.expires = time.Now().Add(ttl)
	close(entry.ready)
	entry.ready = nil
	sourcePackageVersions.Unlock()
	return facts.Package, version
}

// Scoop installs from the local bucket checkout. In offline or slow network
// conditions its CLI package manifest still identifies the version this host
// can request. An installed app's copy of manifest.json is never used here.
func localScoopCodexVersion(opts Options) string {
	if resolvePlatform(opts) != platformWindows {
		return ""
	}
	root := envLookup(resolveEnvMap(opts), "SCOOP")
	if root == "" {
		root = filepath.Join(ResolveHostHome(opts), "scoop")
	}
	if !filepath.IsAbs(root) {
		return ""
	}
	var m scoopCodexManifest
	if readInstallJSON(filepath.Join(root, "buckets", "main", "bucket", "codex.json"), &m) && m.entry(opts) != "" {
		return m.Version
	}
	return ""
}

type scoopCodexManifest struct {
	Version      string
	Homepage     string
	Architecture map[string]struct{ URL, Hash string }
	Bin          json.RawMessage
}

// Accept only an exact OpenAI release asset for this architecture and the
// executable the manifest maps to the codex command.
func (m scoopCodexManifest) entry(opts Options) string {
	if m.Homepage != "https://github.com/openai/codex" || exactSourceVersion(m.Version) == "" {
		return ""
	}
	arch := map[string]string{"x64": "64bit", "arm64": "arm64"}[resolveArch(opts)]
	target := m.Architecture[arch]
	_, triple, _ := codexTarget(opts)
	base := "https://github.com/openai/codex/releases/download/rust-v" + m.Version + "/"
	digest, err := hex.DecodeString(target.Hash)
	asset, _, _ := strings.Cut(target.URL, "#")
	if arch == "" || triple == "" || err != nil || len(digest) != 32 {
		return ""
	}
	direct := "codex-" + triple + ".exe"
	switch asset {
	case base + "codex-package-" + triple + ".tar.gz":
		direct = "bin/codex.exe"
	case base + direct + ".zip", base + direct:
	default:
		return ""
	}
	var entries []json.RawMessage
	if json.Unmarshal(m.Bin, &entries) != nil {
		entries = []json.RawMessage{m.Bin}
	}
	for _, entry := range entries {
		var source, alias string
		if json.Unmarshal(entry, &source) == nil {
			alias = strings.TrimSuffix(filepath.Base(source), ".exe")
		} else {
			var pair []string
			if json.Unmarshal(entry, &pair) != nil || len(pair) < 2 {
				continue
			}
			source, alias = pair[0], pair[1]
		}
		source = filepath.ToSlash(source)
		if alias == "codex" && (source == direct || source == "codex.exe" && direct != "bin/codex.exe") {
			return source
		}
	}
	return ""
}

func fetchSourcePackageVersion(ctx context.Context, facts sourcePackageMetadata, opts Options) string {
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, facts.URL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "AIH-Toolkit")
	client := opts.HTTPClient
	if client == nil {
		client, err = sourceRegistryClient(opts, 2500*time.Millisecond)
		if err != nil {
			return ""
		}
		defer client.CloseIdleConnections()
	}
	response, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return ""
	}
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || len(body) > limit {
		return ""
	}
	return publishedPackageVersion(facts, body, opts)
}

func publishedPackageVersion(f sourcePackageMetadata, body []byte, opts Options) string {
	switch f.Method {
	case "npm":
		var m struct {
			Name, Version        string
			Bin                  map[string]string
			OptionalDependencies map[string]string
		}
		if json.Unmarshal(body, &m) != nil || m.Name != f.Package || !validPackageBin(m.Bin[registryCLIBins[f.Package]]) {
			return ""
		}
		if m.Name == "@openai/codex" {
			suffix, _, _ := codexTarget(opts)
			if m.OptionalDependencies["@openai/codex-"+suffix] != "npm:@openai/codex@"+m.Version+"-"+suffix {
				return ""
			}
		}
		return exactSourceVersion(m.Version)
	case "cask", "formula":
		var m struct {
			Token, Name, Version string
			Versions             struct{ Stable string }
		}
		// Cask "name" is an array, while a formula's "name" is a string.
		if f.Method == "cask" {
			var c struct{ Token, Version string }
			if json.Unmarshal(body, &c) == nil && c.Token == f.Package {
				return c.Version
			}
			return ""
		}
		if json.Unmarshal(body, &m) == nil && m.Name == f.Package {
			return m.Versions.Stable
		}
	case "codex-release":
		var m struct {
			Tag    string `json:"tag_name"`
			Assets []struct{ Name string }
		}
		if json.Unmarshal(body, &m) != nil || !strings.HasPrefix(m.Tag, "rust-v") {
			return ""
		}
		for _, asset := range m.Assets {
			if asset.Name == f.Package+".tar.gz" {
				return exactSourceVersion(strings.TrimPrefix(m.Tag, "rust-v"))
			}
		}
	case "scoop":
		var m struct {
			Version      string
			Architecture map[string]json.RawMessage
		}
		if json.Unmarshal(body, &m) != nil {
			return ""
		}
		if len(m.Architecture) > 0 {
			arch := map[string]string{"x64": "64bit", "arm64": "arm64"}[resolveArch(opts)]
			if len(m.Architecture[arch]) == 0 {
				return ""
			}
		}
		return m.Version
	case "winget":
		var dirs []struct{ Name, Type string }
		if json.Unmarshal(body, &dirs) != nil {
			return ""
		}
		latest := ""
		for _, dir := range dirs {
			if dir.Type != "dir" || exactSourceVersion(dir.Name) == "" {
				continue
			}
			if latest == "" {
				latest = dir.Name
				continue
			}
			if cmp := CompareVersions(latest, dir.Name); cmp != nil && *cmp < 0 {
				latest = dir.Name
			}
		}
		return latest
	case "choco":
		return chocolateyLatestPackage(body, f.Package)
	}
	return ""
}

func validPackageBin(entry string) bool {
	entry = path.Clean(entry)
	return entry != "" && entry != "." && entry != ".." && !strings.HasPrefix(entry, "../") && !path.IsAbs(entry)
}
func exactSourceVersion(version string) string {
	v, ok := NormalizeVersionString(version)
	if ok && v == version {
		return v
	}
	return ""
}

func chocolateyLatestPackage(body []byte, pkg string) string {
	var feed struct {
		Entries []struct {
			Package    string `xml:"title"`
			Properties struct {
				Version string
				Latest  bool `xml:"IsLatestVersion"`
			} `xml:"properties"`
		} `xml:"entry"`
	}
	if xml.Unmarshal(body, &feed) != nil {
		return ""
	}
	for _, e := range feed.Entries {
		if strings.EqualFold(e.Package, pkg) && e.Properties.Latest {
			return e.Properties.Version
		}
	}
	return ""
}

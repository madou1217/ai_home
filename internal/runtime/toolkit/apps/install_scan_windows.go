//go:build windows

package apps

import (
	"encoding/xml"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

func readWindowsRegistryFacts() []windowsRegistryFact {
	var facts []windowsRegistryFact
	for _, hive := range []struct {
		key  registry.Key
		name string
	}{{registry.CURRENT_USER, "HKEY_CURRENT_USER"}, {registry.LOCAL_MACHINE, "HKEY_LOCAL_MACHINE"}} {
		for _, rel := range []string{RegPathUninstall, RegPathUninstallWOW64} {
			parent, err := registry.OpenKey(hive.key, rel, registry.READ)
			if err != nil {
				continue
			}
			subkeys, _ := parent.ReadSubKeyNames(-1)
			for _, name := range subkeys {
				child, err := registry.OpenKey(parent, name, registry.QUERY_VALUE)
				if err != nil {
					continue
				}
				msi, _, _ := child.GetIntegerValue("WindowsInstaller")
				f := windowsRegistryFact{keyPath: filepath.Join(hive.name, rel, name), msi: msi == 1,
					owner: readRegistryStringValue(child, "WinGetPackageIdentifier", false), source: readRegistryStringValue(child, "WinGetSourceIdentifier", false), name: readRegistryStringValue(child, "DisplayName", false),
					directory: readRegistryStringValue(child, "InstallLocation", true), icon: readRegistryStringValue(child, "DisplayIcon", true), version: readRegistryStringValue(child, "DisplayVersion", false), scope: "machine"}
				if hive.key == registry.CURRENT_USER {
					f.scope = "user"
				}
				child.Close()
				facts = append(facts, f)
			}
			parent.Close()
		}
	}
	return facts
}

func readWindowsAppxFacts() []windowsAppxFact {
	// Only inspect installations registered for this user. WindowsApps leftovers
	// and obsolete LocalAppData package folders do not establish installation.
	root, err := registry.OpenKey(registry.CURRENT_USER, `Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages`, registry.READ)
	if err != nil {
		return nil
	}
	defer root.Close()
	ids, _ := root.ReadSubKeyNames(-1)
	var out []windowsAppxFact
	for _, id := range ids {
		key, err := registry.OpenKey(root, id, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		dir := readRegistryStringValue(key, "PackageRootFolder", true)
		key.Close()
		if !filepath.IsAbs(dir) {
			continue
		}
		p, err := os.Open(filepath.Join(dir, "AppxManifest.xml"))
		if err != nil {
			continue
		}
		var manifest struct {
			Identity struct {
				Version string `xml:"Version,attr"`
			} `xml:"Identity"`
			Display string `xml:"Properties>DisplayName"`
			Apps    []struct {
				Executable string `xml:"Executable,attr"`
			} `xml:"Applications>Application"`
		}
		err = xml.NewDecoder(io.LimitReader(p, 512*1024)).Decode(&manifest)
		p.Close()
		if err != nil {
			continue
		}
		for _, app := range manifest.Apps {
			if filepath.IsLocal(app.Executable) {
				out = append(out, windowsAppxFact{display: manifest.Display, executable: filepath.Join(dir, app.Executable), version: manifest.Identity.Version})
			}
		}
	}
	return out
}

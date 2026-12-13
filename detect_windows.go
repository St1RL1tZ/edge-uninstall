//go:build windows

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"edgeuninstall/internal/logic"
)

var edgeExeNames = []string{
	"msedge.exe",
	"msedge_beta.exe",
	"msedge_dev.exe",
	"msedge_canary.exe",
}

func isEdgeExe(name string) bool {
	for _, n := range edgeExeNames {
		if strings.EqualFold(name, n) {
			return true
		}
	}
	return false
}

// edgeRoot is a directory where an Edge installation may be located.
type edgeRoot struct {
	Path    string
	PerUser bool // true for %LocalAppData%\Microsoft\Edge
}

// edgeInfo describes what is installed on this computer.
type edgeInfo struct {
	Roots     []edgeRoot          // existing "...\Microsoft\Edge" directories
	Versions  map[string][]string // Application directory -> versions, newest first
	Exes      []string            // msedge*.exe files found
	Setup     string              // official uninstaller (setup.exe), if found
	Uninstall []logic.RegKey      // Edge entries in "Installed apps" (registry)
	Legacy    bool                // the old EdgeHTML browser of Windows 10 is present
}

// Installed reports whether the browser itself is present (files or an entry
// in "Installed apps").
func (e *edgeInfo) Installed() bool {
	return len(e.Exes) > 0 || len(e.Uninstall) > 0
}

// Found reports whether anything related to Edge was found at all.
func (e *edgeInfo) Found() bool {
	return len(e.Roots) > 0 || len(e.Uninstall) > 0
}

// NewestVersion returns the newest version number found, or "".
func (e *edgeInfo) NewestVersion() string {
	for _, vers := range e.Versions {
		if len(vers) > 0 {
			return vers[0]
		}
	}
	return ""
}

// edgeRoots returns the directories that may contain an Edge installation:
// the system-wide locations under Program Files (Edge is a 32-bit application
// on x64 Windows and a native 64-bit one on ARM64) and the per-user location
// used when Edge was installed for the current user only.
func edgeRoots() []edgeRoot {
	var res []edgeRoot
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "ProgramW6432"} {
		if v := os.Getenv(env); v != "" {
			res = append(res, edgeRoot{Path: filepath.Join(v, "Microsoft", "Edge")})
		}
	}
	if v := os.Getenv("LocalAppData"); v != "" {
		res = append(res, edgeRoot{Path: filepath.Join(v, "Microsoft", "Edge"), PerUser: true})
	}
	seen := map[string]bool{}
	out := make([]edgeRoot, 0, len(res))
	for _, r := range res {
		k := strings.ToLower(r.Path)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, r)
	}
	return out
}

func dirNames(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names
}

// findEdgeExes returns all msedge*.exe files in the Application folder of
// root. Only that folder is scanned: the per-user root also holds the profile
// data, which may contain tens of thousands of files.
func findEdgeExes(root string) []string {
	var res []string
	app := filepath.Join(root, "Application")
	if !dirExists(app) {
		return res
	}
	_ = filepath.WalkDir(app, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entry: skip it
		}
		if !d.IsDir() && isEdgeExe(d.Name()) {
			res = append(res, p)
		}
		return nil
	})
	return res
}

// edgeExesPresent reports whether any Edge browser executable still exists.
func edgeExesPresent() bool {
	for _, r := range edgeRoots() {
		app := filepath.Join(r.Path, "Application")
		if !dirExists(app) {
			continue
		}
		found := false
		_ = filepath.WalkDir(app, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.IsDir() && isEdgeExe(d.Name()) {
				found = true
				return fs.SkipAll
			}
			return nil
		})
		if found {
			return true
		}
	}
	return false
}

func findSetup(e *edgeInfo) string {
	for _, root := range e.Roots {
		app := filepath.Join(root.Path, "Application")
		for _, v := range e.Versions[app] {
			candidates := []string{
				filepath.Join(app, v, "Installer", "setup.exe"),
				filepath.Join(app, v, "setup.exe"),
			}
			for _, p := range candidates {
				if fileExists(p) {
					return p
				}
			}
		}
		if p := filepath.Join(app, "Installer", "setup.exe"); fileExists(p) {
			return p
		}
	}
	return ""
}

// findUninstallEntries returns the Edge entries registered in "Installed apps".
func findUninstallEntries() []logic.RegKey {
	var res []logic.RegKey
	for _, base := range []string{
		`HKLM\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`,
		`HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`,
		`HKCU\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`,
	} {
		out, err := regQuery(base, "/s")
		if err != nil {
			continue
		}
		for _, k := range logic.ParseRegTree(out) {
			if k.Values["uninstallstring"] == "" {
				continue
			}
			if logic.IsEdgeAppName(k.Values["displayname"]) || logic.IsEdgeAppName(logic.LastComponent(k.Path)) {
				res = append(res, k)
			}
		}
	}
	return res
}

// findEdgeUpdateClients returns the registry keys under EdgeUpdate\Clients
// that belong to the Edge browser (all channels, but not WebView2).
func findEdgeUpdateClients() []string {
	var res []string
	for _, base := range []string{
		`HKLM\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients`,
		`HKLM\SOFTWARE\Microsoft\EdgeUpdate\Clients`,
	} {
		out, err := regQuery(base, "/s")
		if err != nil {
			continue
		}
		for _, k := range logic.ParseRegTree(out) {
			if !strings.EqualFold(logic.LastComponent(k.Path), "Clients") && logic.IsEdgeAppName(k.Values["name"]) {
				res = append(res, k.Path)
			}
		}
	}
	return res
}

// detectEdge inspects the file system and the registry.
func detectEdge() *edgeInfo {
	e := &edgeInfo{Versions: map[string][]string{}}
	for _, r := range edgeRoots() {
		if !dirExists(r.Path) {
			continue
		}
		e.Roots = append(e.Roots, r)
		app := filepath.Join(r.Path, "Application")
		e.Versions[app] = logic.SortVersionsDesc(dirNames(app))
		e.Exes = append(e.Exes, findEdgeExes(r.Path)...)
	}
	e.Setup = findSetup(e)
	e.Uninstall = findUninstallEntries()
	e.Legacy = fileExists(filepath.Join(sysRoot(), `SystemApps\Microsoft.MicrosoftEdge_8wekyb3d8bbwe\MicrosoftEdge.exe`))
	return e
}

// osDescription returns a short description of the Windows version.
// edgeCoreDirs returns the existing Microsoft\EdgeCore directories. This
// folder holds engine files shared by Edge, WebView2 and Copilot.
func edgeCoreDirs() []string {
	var res []string
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "ProgramW6432"} {
		if v := os.Getenv(env); v != "" {
			res = append(res, filepath.Join(v, "Microsoft", "EdgeCore"))
		}
	}
	var out []string
	for _, d := range uniqueStrings(res) {
		if dirExists(d) {
			out = append(out, d)
		}
	}
	return out
}

func osDescription() string {
	out, err := regQuery(`HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`)
	if err != nil {
		return "Windows"
	}
	keys := logic.ParseRegTree(out)
	if len(keys) == 0 {
		return "Windows"
	}
	v := keys[0].Values
	product := v["productname"]
	if product == "" {
		product = "Windows"
	}
	release := v["displayversion"]
	if release == "" {
		release = v["releaseid"]
	}
	build := v["currentbuildnumber"]
	desc := product
	if release != "" {
		desc += " " + release
	}
	if build != "" {
		desc += " (сборка " + build + ")"
	}
	return desc
}

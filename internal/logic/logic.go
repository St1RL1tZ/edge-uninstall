// Package logic contains pure, OS-independent helpers used by the Edge
// uninstaller. Everything here is unit-tested on any platform.
package logic

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Options holds the parsed command-line options.
type Options struct {
	Yes            bool // -y: no questions
	DryRun         bool // -dry-run: only show what would be done
	DeleteData     bool // -delete-data: delete profile data of all users
	KeepData       bool // -keep-data: keep profile data
	Force          bool // -force: allow forced cleanup without asking
	NoForce        bool // -no-force: never do forced cleanup
	Block          bool // -block-reinstall: block reinstallation
	NoBlock        bool // -no-block: do not block reinstallation
	NoRestorePoint bool // -no-restore-point: skip the restore point
	RemoveEdgeCore bool // -remove-edgecore: also delete the shared EdgeCore folder
	Unblock        bool // -unblock: remove the reinstall block and exit
	Help           bool // -help
}

var flagTable = map[string]string{
	"y":                "yes",
	"yes":              "yes",
	"dry-run":          "dry-run",
	"dryrun":           "dry-run",
	"delete-data":      "delete-data",
	"keep-data":        "keep-data",
	"force":            "force",
	"no-force":         "no-force",
	"block":            "block",
	"block-reinstall":  "block",
	"no-block":         "no-block",
	"unblock":          "unblock",
	"no-restore-point": "no-restore-point",
	"remove-edgecore":  "remove-edgecore",
	"h":                "help",
	"help":             "help",
	"?":                "help",
}

// ParseArgs parses the command-line arguments. Flags may be written with a
// leading "-", "--" or "/" (Windows style) and are case-insensitive.
func ParseArgs(args []string) (Options, error) {
	var o Options
	for _, a := range args {
		name := strings.ToLower(strings.TrimSpace(a))
		switch {
		case strings.HasPrefix(name, "--"):
			name = name[2:]
		case strings.HasPrefix(name, "-"):
			name = name[1:]
		case strings.HasPrefix(name, "/"):
			name = name[1:]
		default:
			return o, fmt.Errorf("неизвестный параметр: %s", a)
		}
		canonical, ok := flagTable[name]
		if !ok {
			return o, fmt.Errorf("неизвестный параметр: %s", a)
		}
		switch canonical {
		case "yes":
			o.Yes = true
		case "dry-run":
			o.DryRun = true
		case "delete-data":
			o.DeleteData = true
		case "keep-data":
			o.KeepData = true
		case "force":
			o.Force = true
		case "no-force":
			o.NoForce = true
		case "block":
			o.Block = true
		case "no-block":
			o.NoBlock = true
		case "unblock":
			o.Unblock = true
		case "no-restore-point":
			o.NoRestorePoint = true
		case "remove-edgecore":
			o.RemoveEdgeCore = true
		case "help":
			o.Help = true
		}
	}
	if o.DeleteData && o.KeepData {
		return o, fmt.Errorf("нельзя указать одновременно -delete-data и -keep-data")
	}
	if o.Force && o.NoForce {
		return o, fmt.Errorf("нельзя указать одновременно -force и -no-force")
	}
	if o.Block && o.NoBlock {
		return o, fmt.Errorf("нельзя указать одновременно -block-reinstall и -no-block")
	}
	if o.Unblock && (o.DeleteData || o.KeepData || o.Force || o.NoForce || o.Block || o.NoBlock || o.RemoveEdgeCore) {
		return o, fmt.Errorf("параметр -unblock несовместим с параметрами удаления")
	}
	return o, nil
}

// IsVersionDir reports whether name looks like an Edge version folder (N.N.N.N).
func IsVersionDir(name string) bool {
	parts := strings.Split(name, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if p == "" || len(p) > 9 {
			return false
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

// CompareVersions compares two dotted numeric versions.
// It returns -1 if a < b, 0 if a == b and 1 if a > b.
func CompareVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		var x, y uint64
		if i < len(as) {
			x, _ = strconv.ParseUint(as[i], 10, 64)
		}
		if i < len(bs) {
			y, _ = strconv.ParseUint(bs[i], 10, 64)
		}
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
	}
	return 0
}

// SortVersionsDesc returns the version-like names sorted newest first.
func SortVersionsDesc(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if IsVersionDir(n) {
			out = append(out, n)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return CompareVersions(out[i], out[j]) > 0
	})
	return out
}

// RegKey is one key of "reg query ... /s" output.
type RegKey struct {
	Path   string
	Values map[string]string // value name (lower case) -> value as string
}

var valueSep = regexp.MustCompile(`[ \t]{2,}`)

// ParseRegTree parses the output of "reg query <key> /s" (or without /s).
// Value names are stored in lower case, because the registry itself is
// case-insensitive.
func ParseRegTree(out string) []RegKey {
	var keys []RegKey
	cur := -1
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimRight(raw, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			if isRegPath(line) {
				keys = append(keys, RegKey{Path: line, Values: map[string]string{}})
				cur = len(keys) - 1
			}
			continue
		}
		if cur < 0 {
			continue
		}
		parts := valueSep.Split(strings.TrimSpace(line), 3)
		if len(parts) < 2 {
			continue
		}
		val := ""
		if len(parts) == 3 {
			val = parts[2]
		}
		keys[cur].Values[strings.ToLower(parts[0])] = val
	}
	return keys
}

func isRegPath(line string) bool {
	upper := strings.ToUpper(line)
	for _, root := range []string{
		"HKEY_LOCAL_MACHINE\\",
		"HKEY_CURRENT_USER\\",
		"HKEY_USERS\\",
		"HKEY_CLASSES_ROOT\\",
		"HKEY_CURRENT_CONFIG\\",
		"HKLM\\",
		"HKCU\\",
		"HKCR\\",
		"HKU\\",
	} {
		if strings.HasPrefix(upper, root) {
			return true
		}
	}
	return false
}

// LastComponent returns the last path component of a registry key path.
func LastComponent(path string) string {
	if i := strings.LastIndex(path, `\`); i >= 0 {
		return path[i+1:]
	}
	return path
}

// IsEdgeAppName reports whether an application name (as shown by Windows in
// "Installed apps" or by the Edge Update client registration) belongs to the
// Microsoft Edge browser: stable, beta, dev or canary channel. It deliberately
// does not match "Microsoft Edge WebView2 Runtime" or "Microsoft Edge Update".
func IsEdgeAppName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if !strings.HasPrefix(n, "microsoft edge") {
		return false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(n, "microsoft edge"))
	switch rest {
	case "", "beta", "dev", "canary":
		return true
	}
	return false
}

// SplitCommandLine splits a Windows command line such as an UninstallString
// ("C:\...\setup.exe" --uninstall --system-level) into the program path and
// its arguments.
func SplitCommandLine(s string) (prog string, args []string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if s[0] == '"' {
		if i := strings.Index(s[1:], `"`); i >= 0 {
			return s[1 : 1+i], strings.Fields(s[1+i+1:])
		}
	}
	lower := strings.ToLower(s)
	if i := strings.Index(lower, ".exe"); i >= 0 {
		return s[:i+4], strings.Fields(s[i+4:])
	}
	if i := strings.IndexByte(s, ' '); i >= 0 {
		return s[:i], strings.Fields(s[i+1:])
	}
	return s, nil
}

// HasArg reports whether args contains the given argument (case-insensitive).
func HasArg(args []string, name string) bool {
	for _, a := range args {
		if strings.EqualFold(a, name) {
			return true
		}
	}
	return false
}

// QuoteArg quotes s as a single Windows command-line argument following the
// rules of CommandLineToArgvW.
func QuoteArg(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n\v\"") {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		backslashes := 0
		for i < len(s) && s[i] == '\\' {
			i++
			backslashes++
		}
		switch {
		case i == len(s):
			b.WriteString(strings.Repeat(`\`, backslashes*2))
		case s[i] == '"':
			b.WriteString(strings.Repeat(`\`, backslashes*2+1))
			b.WriteByte('"')
		default:
			b.WriteString(strings.Repeat(`\`, backslashes))
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

// JoinArgs quotes and joins arguments into a Windows command line.
func JoinArgs(args []string) string {
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = QuoteArg(a)
	}
	return strings.Join(parts, " ")
}

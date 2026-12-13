package logic

import (
	"reflect"
	"testing"
)

func TestIsVersionDir(t *testing.T) {
	ok := []string{"140.0.3485.54", "0.0.0.0", "120.0.2210.91"}
	bad := []string{"", "140.0.3485", "140.0.3485.54.1", "140.0.3485.x", "Installer", "1.2.3.", ".1.2.3.4", "1.2.3.4 "}
	for _, s := range ok {
		if !IsVersionDir(s) {
			t.Errorf("IsVersionDir(%q) = false, want true", s)
		}
	}
	for _, s := range bad {
		if IsVersionDir(s) {
			t.Errorf("IsVersionDir(%q) = true, want false", s)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"140.0.3485.54", "140.0.3485.54", 0},
		{"140.0.3485.54", "140.0.3485.9", 1},
		{"140.0.3485.9", "140.0.3485.54", -1},
		{"141.0.0.0", "140.9.999.999", 1},
		{"99.0.0.0", "100.0.0.0", -1},
	}
	for _, c := range cases {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestSortVersionsDesc(t *testing.T) {
	got := SortVersionsDesc([]string{"Installer", "120.0.2210.91", "140.0.3485.54", "readme.txt", "139.0.3400.1", "140.0.3485.9"})
	want := []string{"140.0.3485.54", "140.0.3485.9", "139.0.3400.1", "120.0.2210.91"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SortVersionsDesc() = %v, want %v", got, want)
	}
}

const regClients = "\r\n" +
	"HKEY_LOCAL_MACHINE\\SOFTWARE\\WOW6432Node\\Microsoft\\EdgeUpdate\\Clients\r\n" +
	"HKEY_LOCAL_MACHINE\\SOFTWARE\\WOW6432Node\\Microsoft\\EdgeUpdate\\Clients\\{56EB18F8-B008-4CBD-B6D2-8C97FE7E9062}\r\n" +
	"    pv    REG_SZ    140.0.3485.54\r\n" +
	"    name    REG_SZ    Microsoft Edge\r\n" +
	"    oopcr    REG_DWORD    0x1\r\n" +
	"\r\n" +
	"HKEY_LOCAL_MACHINE\\SOFTWARE\\WOW6432Node\\Microsoft\\EdgeUpdate\\Clients\\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}\r\n" +
	"    pv    REG_SZ    140.0.3485.54\r\n" +
	"    name    REG_SZ    Microsoft Edge WebView2 Runtime\r\n" +
	"\r\n" +
	"HKEY_LOCAL_MACHINE\\SOFTWARE\\WOW6432Node\\Microsoft\\EdgeUpdate\\Clients\\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}_x64\r\n" +
	"    name    REG_SZ    Microsoft Edge Beta\r\n" +
	"ИНФОРМАЦИЯ: Нет запущенных задач, соответствующих указанным критериям.\r\n"

func TestParseRegTree(t *testing.T) {
	keys := ParseRegTree(regClients)
	if len(keys) != 4 {
		t.Fatalf("got %d keys, want 4: %+v", len(keys), keys)
	}
	if got := keys[1].Values["name"]; got != "Microsoft Edge" {
		t.Errorf("name of first client = %q", got)
	}
	if got := keys[1].Values["oopcr"]; got != "0x1" {
		t.Errorf("oopcr = %q", got)
	}
	if got := keys[2].Values["name"]; got != "Microsoft Edge WebView2 Runtime" {
		t.Errorf("name of second client = %q", got)
	}
	if got := LastComponent(keys[1].Path); got != "{56EB18F8-B008-4CBD-B6D2-8C97FE7E9062}" {
		t.Errorf("LastComponent = %q", got)
	}
}

func TestIsEdgeAppName(t *testing.T) {
	yes := []string{"Microsoft Edge", "microsoft edge", " Microsoft Edge ", "Microsoft Edge Beta", "Microsoft Edge Dev", "Microsoft Edge Canary"}
	no := []string{"Microsoft Edge WebView2 Runtime", "Microsoft Edge Update", "Microsoft EdgeWebView", "Google Chrome", "", "MicrosoftEdge"}
	for _, s := range yes {
		if !IsEdgeAppName(s) {
			t.Errorf("IsEdgeAppName(%q) = false, want true", s)
		}
	}
	for _, s := range no {
		if IsEdgeAppName(s) {
			t.Errorf("IsEdgeAppName(%q) = true, want false", s)
		}
	}
}

func TestSplitCommandLine(t *testing.T) {
	prog, args := SplitCommandLine(`"C:\Program Files (x86)\Microsoft\Edge\Application\140.0.3485.54\Installer\setup.exe" --uninstall --msedge --channel=stable --system-level --verbose-logging`)
	if prog != `C:\Program Files (x86)\Microsoft\Edge\Application\140.0.3485.54\Installer\setup.exe` {
		t.Errorf("prog = %q", prog)
	}
	want := []string{"--uninstall", "--msedge", "--channel=stable", "--system-level", "--verbose-logging"}
	if !reflect.DeepEqual(args, want) {
		t.Errorf("args = %v, want %v", args, want)
	}

	prog, args = SplitCommandLine(`C:\Edge\setup.exe --uninstall`)
	if prog != `C:\Edge\setup.exe` || !reflect.DeepEqual(args, []string{"--uninstall"}) {
		t.Errorf("unquoted: prog = %q, args = %v", prog, args)
	}

	prog, args = SplitCommandLine(`"C:\Edge\setup.exe"`)
	if prog != `C:\Edge\setup.exe` || len(args) != 0 {
		t.Errorf("no args: prog = %q, args = %v", prog, args)
	}

	prog, args = SplitCommandLine("")
	if prog != "" || len(args) != 0 {
		t.Errorf("empty: prog = %q, args = %v", prog, args)
	}

	if !HasArg([]string{"--uninstall", "--system-level"}, "--UNINSTALL") {
		t.Errorf("HasArg should be case-insensitive")
	}
	if HasArg([]string{"--uninstall"}, "--force-uninstall") {
		t.Errorf("HasArg returned true for a missing argument")
	}
}

func TestQuoteArg(t *testing.T) {
	cases := map[string]string{
		"":                       `""`,
		"abc":                    "abc",
		"a b":                    `"a b"`,
		`a"b`:                    `"a\"b"`,
		`a\`:                     `a\`,
		`a\"b`:                   `"a\\\"b"`,
		`C:\Program Files (x86)`: `"C:\Program Files (x86)"`,
	}
	for in, want := range cases {
		if got := QuoteArg(in); got != want {
			t.Errorf("QuoteArg(%q) = %q, want %q", in, got, want)
		}
	}
	if got := JoinArgs([]string{"-y", "a b", ""}); got != `-y "a b" ""` {
		t.Errorf("JoinArgs = %q", got)
	}
}

func TestParseArgs(t *testing.T) {
	o, err := ParseArgs([]string{"-y", "/force", "--delete-data", "-no-restore-point"})
	if err != nil {
		t.Fatal(err)
	}
	if !o.Yes || !o.Force || !o.DeleteData || !o.NoRestorePoint || o.DryRun {
		t.Errorf("unexpected options: %+v", o)
	}

	if _, err := ParseArgs([]string{"-delete-data", "-keep-data"}); err == nil {
		t.Error("expected conflict error")
	}
	if _, err := ParseArgs([]string{"-force", "/no-force"}); err == nil {
		t.Error("expected conflict error")
	}
	if _, err := ParseArgs([]string{"-block", "-no-block"}); err == nil {
		t.Error("expected conflict error")
	}
	if _, err := ParseArgs([]string{"-bogus"}); err == nil {
		t.Error("expected unknown flag error")
	}
	if _, err := ParseArgs([]string{"file.txt"}); err == nil {
		t.Error("expected error for positional argument")
	}
	o, err = ParseArgs([]string{"-unblock"})
	if err != nil || !o.Unblock {
		t.Errorf("unblock: %+v, %v", o, err)
	}
	o, err = ParseArgs([]string{"/?"})
	if err != nil || !o.Help {
		t.Errorf("help: %+v, %v", o, err)
	}
}

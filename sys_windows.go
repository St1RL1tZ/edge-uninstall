//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"edgeuninstall/internal/logic"
)

// ---------------------------------------------------------------------------
// Paths of the built-in Windows command-line tools.
// ---------------------------------------------------------------------------

func sysRoot() string {
	if r := os.Getenv("SystemRoot"); r != "" {
		return r
	}
	return `C:\Windows`
}

func systemDrive() string {
	if d := os.Getenv("SystemDrive"); d != "" {
		return d
	}
	return "C:"
}

// system32 returns the full path of a tool in %SystemRoot%\System32.
// Using absolute paths avoids picking up a different tool from PATH.
func system32(name string) string {
	return filepath.Join(sysRoot(), "System32", name)
}

func regExe() string { return system32("reg.exe") }

// ---------------------------------------------------------------------------
// Running helper programs.
// ---------------------------------------------------------------------------

func errText(err error) string {
	if err == nil {
		return ""
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return fmt.Sprintf("код возврата %d", ee.ExitCode())
	}
	return err.Error()
}

func indent(s string) string {
	return strings.ReplaceAll(strings.TrimRight(s, "\r\n"), "\n", "\n       ")
}

// runCmd executes a console helper (reg, taskkill, icacls, ...) with its
// window hidden, captures its output and records everything in the log.
func runCmd(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	text := oemToUTF8(out)
	logf("CMD: %s %s", name, logic.JoinArgs(args))
	if strings.TrimSpace(text) != "" {
		if len(text) > 2000 {
			logf("  OUT: %s ... (вывод обрезан, всего %d байт)", indent(text[:2000]), len(text))
		} else {
			logf("  OUT: %s", indent(text))
		}
	}
	if err != nil {
		logf("  ERR: %s", errText(err))
	}
	return text, err
}

// runSetup starts the Edge uninstaller and waits for it to finish.
// The uninstaller is a GUI application, so its window is not hidden.
func runSetup(path string, args []string, timeout time.Duration) (int, error) {
	cmd := exec.Command(path, args...)
	cmd.Dir = filepath.Dir(path)
	if err := cmd.Start(); err != nil {
		return -1, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			return 0, nil
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), nil
		}
		return -1, err
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-done
		return -1, errors.New("превышено время ожидания деинсталлятора")
	}
}

// ---------------------------------------------------------------------------
// Registry (through reg.exe; all paths are absolute and explicit about the
// 32/64-bit view).
// ---------------------------------------------------------------------------

func regKeyExists(key string) bool {
	_, err := runCmd(regExe(), "query", key)
	return err == nil
}

func regValueExists(key, name string) bool {
	_, err := runCmd(regExe(), "query", key, "/v", name)
	return err == nil
}

func regAddDWORD(key, name string, value uint32) error {
	_, err := runCmd(regExe(), "add", key, "/v", name, "/t", "REG_DWORD", "/d",
		strconv.FormatUint(uint64(value), 10), "/f")
	return err
}

// regDeleteTree removes a key with all its subkeys. A missing key is not an
// error; the function reports whether something was actually deleted.
func regDeleteTree(key string) (bool, error) {
	_, err := runCmd(regExe(), "delete", key, "/f")
	if err == nil {
		return true, nil
	}
	if !regKeyExists(key) {
		return false, nil
	}
	return false, err
}

// regDeleteValue removes a single value. A missing value is not an error.
func regDeleteValue(key, name string) (bool, error) {
	if !regValueExists(key, name) {
		return false, nil
	}
	_, err := runCmd(regExe(), "delete", key, "/v", name, "/f")
	if err != nil {
		return false, err
	}
	return true, nil
}

func regQuery(key string, args ...string) (string, error) {
	all := append([]string{"query", key}, args...)
	return runCmd(regExe(), all...)
}

// ---------------------------------------------------------------------------
// Processes and services.
// ---------------------------------------------------------------------------

var edgeProcessNames = []string{
	"msedge.exe",
	"msedge_beta.exe",
	"msedge_dev.exe",
	"msedge_canary.exe",
	"MicrosoftEdgeUpdate.exe",
}

func killProcess(image string) {
	_, _ = runCmd(system32("taskkill.exe"), "/F", "/T", "/IM", image)
}

// killEdgeProcesses closes the browser (all users) and the updater.
func killEdgeProcesses() {
	for _, name := range edgeProcessNames {
		killProcess(name)
	}
}

func stopEdgeServices() {
	for _, svc := range []string{"edgeupdate", "edgeupdatem"} {
		_, _ = runCmd(system32("net.exe"), "stop", svc, "/y")
	}
}

// ---------------------------------------------------------------------------
// Files and directories.
// ---------------------------------------------------------------------------

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

const adminsSID = "*S-1-5-32-544" // built-in Administrators group

// forceRemoveDir deletes a directory tree even if it is owned by
// TrustedInstaller or contains read-only files. It first stops the Edge
// processes, then gives the Administrators group ownership and full control.
func forceRemoveDir(dir string) error {
	if !dirExists(dir) {
		return nil
	}
	var lastErr error
	for attempt := 1; attempt <= 4; attempt++ {
		killEdgeProcesses()
		_, _ = runCmd(system32("attrib.exe"), "-R", "-S", "-H", filepath.Join(dir, "*"), "/S", "/D")
		_, _ = runCmd(system32("icacls.exe"), dir, "/setowner", adminsSID, "/T", "/C", "/Q")
		_, _ = runCmd(system32("icacls.exe"), dir, "/grant", adminsSID+":(OI)(CI)F", "/T", "/C", "/Q")

		lastErr = os.RemoveAll(dir)
		if !dirExists(dir) {
			return nil
		}
		if lastErr == nil {
			lastErr = errors.New("папка не была удалена")
		}
		logf("Попытка %d удалить %s не удалась: %v", attempt, dir, lastErr)
		time.Sleep(2 * time.Second)
	}
	return lastErr
}

// userProfileDirs returns the profile directories of the real user accounts
// (C:\Users\<name>), without the special system profiles.
func userProfileDirs() []string {
	var res []string
	// Not filepath.Join: it would turn "C:" + "Users" into "C:Users".
	users := systemDrive() + `\Users`
	entries, err := os.ReadDir(users)
	if err != nil {
		return res
	}
	skip := map[string]bool{
		"public":       true,
		"default":      true,
		"default user": true,
		"all users":    true,
	}
	for _, e := range entries {
		if !e.IsDir() || skip[strings.ToLower(e.Name())] {
			continue
		}
		res = append(res, filepath.Join(users, e.Name()))
	}
	return res
}

// uniqueStrings removes duplicates (case-insensitive), keeping the order.
func uniqueStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" {
			continue
		}
		k := strings.ToLower(s)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, s)
	}
	return out
}

//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"edgeuninstall/internal/logic"
)

var (
	modShell32          = syscall.NewLazyDLL("shell32.dll")
	procIsUserAnAdmin   = modShell32.NewProc("IsUserAnAdmin")
	procShellExecuteExW = modShell32.NewProc("ShellExecuteExW")
)

const (
	seeMaskNoCloseProcess = 0x00000040
	swShowNormal          = 1
	errorCancelled        = 1223 // ERROR_CANCELLED: the UAC prompt was declined
)

// shellExecuteInfoW mirrors the Win32 SHELLEXECUTEINFOW structure.
type shellExecuteInfoW struct {
	cbSize       uint32
	fMask        uint32
	hwnd         uintptr
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     uintptr
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    uintptr
	dwHotKey     uint32
	hIconOrMon   uintptr
	hProcess     uintptr
}

// isAdmin reports whether the process runs with an elevated (administrator)
// token.
func isAdmin() bool {
	if procOK(procIsUserAnAdmin) {
		r, _, _ := procIsUserAnAdmin.Call()
		return r != 0
	}
	// Fallback: "net session" succeeds only for administrators.
	cmd := exec.Command(system32("net.exe"), "session")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run() == nil
}

// relaunchElevated starts this program again with administrator rights
// (the UAC prompt is shown by Windows). It does not wait for the new process.
func relaunchElevated(args []string) error {
	if !procOK(procShellExecuteExW) {
		return errors.New("ShellExecuteEx недоступен в этой системе")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, err := syscall.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	file, err := syscall.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	var params *uint16
	if len(args) > 0 {
		params, err = syscall.UTF16PtrFromString(logic.JoinArgs(args))
		if err != nil {
			return err
		}
	}
	dir, err := syscall.UTF16PtrFromString(filepath.Dir(exe))
	if err != nil {
		return err
	}

	sei := shellExecuteInfoW{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		fMask:        seeMaskNoCloseProcess,
		lpVerb:       verb,
		lpFile:       file,
		lpParameters: params,
		lpDirectory:  dir,
		nShow:        swShowNormal,
	}
	r, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if r == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno == errorCancelled {
			return errors.New("запрос прав администратора отклонён пользователем")
		}
		if callErr != nil && callErr != syscall.Errno(0) {
			return fmt.Errorf("ShellExecuteEx: %v", callErr)
		}
		return errors.New("ShellExecuteEx: неизвестная ошибка")
	}
	return nil
}

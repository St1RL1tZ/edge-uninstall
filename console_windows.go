//go:build windows

package main

import (
	"bufio"
	"io"
	"os"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

// Console I/O goes through WriteConsoleW/ReadConsoleW (UTF-16) instead of
// plain byte writes, so that Russian text is displayed correctly regardless
// of the console code page.

var (
	modKernel32                    = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode             = modKernel32.NewProc("GetConsoleMode")
	procWriteConsoleW              = modKernel32.NewProc("WriteConsoleW")
	procReadConsoleW               = modKernel32.NewProc("ReadConsoleW")
	procSetConsoleTextAttribute    = modKernel32.NewProc("SetConsoleTextAttribute")
	procGetConsoleScreenBufferInfo = modKernel32.NewProc("GetConsoleScreenBufferInfo")
	procGetOEMCP                   = modKernel32.NewProc("GetOEMCP")
	procMultiByteToWideChar        = modKernel32.NewProc("MultiByteToWideChar")
	procWideCharToMultiByte        = modKernel32.NewProc("WideCharToMultiByte")
)

// Foreground colour bits for SetConsoleTextAttribute.
const (
	fgBlue      uint16 = 0x0001
	fgGreen     uint16 = 0x0002
	fgRed       uint16 = 0x0004
	fgIntensity uint16 = 0x0008
)

const (
	colDefault uint16 = 0x0007
	colGreen          = fgGreen | fgIntensity
	colRed            = fgRed | fgIntensity
	colYellow         = fgRed | fgGreen | fgIntensity
	colCyan           = fgBlue | fgGreen | fgIntensity
	colGray           = fgIntensity
)

type consoleScreenBufferInfo struct {
	Size              [2]int16
	CursorPosition    [2]int16
	Attributes        uint16
	Window            [4]int16
	MaximumWindowSize [2]int16
}

// procOK reports whether a procedure can be resolved. It is checked before
// the first call, because syscall.LazyProc.Call panics when the DLL or the
// procedure cannot be found.
func procOK(p *syscall.LazyProc) bool {
	return p.Find() == nil
}

func isConsoleHandle(h syscall.Handle) bool {
	if h == 0 || h == syscall.InvalidHandle || !procOK(procGetConsoleMode) {
		return false
	}
	var mode uint32
	r, _, _ := procGetConsoleMode.Call(uintptr(h), uintptr(unsafe.Pointer(&mode)))
	return r != 0
}

// conOut is an io.Writer for the standard output.
type conOut struct {
	file   *os.File
	handle syscall.Handle
	isCon  bool
	attr   uint16
}

func newConOut(f *os.File, std int) *conOut {
	c := &conOut{file: f, attr: colDefault}
	if h, err := syscall.GetStdHandle(std); err == nil && isConsoleHandle(h) {
		c.handle = h
		c.isCon = true
		var info consoleScreenBufferInfo
		if procOK(procGetConsoleScreenBufferInfo) {
			if r, _, _ := procGetConsoleScreenBufferInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&info))); r != 0 {
				c.attr = info.Attributes
			}
		}
	}
	return c
}

func (c *conOut) Write(p []byte) (int, error) {
	if !c.isCon || !procOK(procWriteConsoleW) {
		return c.file.Write(p)
	}
	s := strings.ReplaceAll(string(p), "\x00", "")
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return c.file.Write(p)
	}
	u = u[:len(u)-1] // drop the terminating NUL added by UTF16FromString
	for len(u) > 0 {
		n := len(u)
		if n > 4096 {
			n = 4096
			// Never split a surrogate pair between two calls.
			if u[n-1] >= 0xD800 && u[n-1] <= 0xDBFF {
				n--
			}
		}
		var written uint32
		r, _, callErr := procWriteConsoleW.Call(
			uintptr(c.handle),
			uintptr(unsafe.Pointer(&u[0])),
			uintptr(n),
			uintptr(unsafe.Pointer(&written)),
			0,
		)
		if r == 0 {
			if callErr != nil && callErr != syscall.Errno(0) {
				return 0, callErr
			}
			return 0, syscall.EINVAL
		}
		if written == 0 {
			return 0, io.ErrShortWrite
		}
		u = u[written:]
	}
	return len(p), nil
}

// setColor changes the text colour; the background is kept.
func (c *conOut) setColor(fg uint16) {
	if !c.isCon || !procOK(procSetConsoleTextAttribute) {
		return
	}
	attr := (c.attr & 0xFFF0) | (fg & 0x000F)
	procSetConsoleTextAttribute.Call(uintptr(c.handle), uintptr(attr))
}

func (c *conOut) resetColor() {
	if !c.isCon || !procOK(procSetConsoleTextAttribute) {
		return
	}
	procSetConsoleTextAttribute.Call(uintptr(c.handle), uintptr(c.attr))
}

// conIn reads lines from the standard input.
type conIn struct {
	file   *os.File
	handle syscall.Handle
	isCon  bool
	reader *bufio.Reader
}

func newConIn(f *os.File, std int) *conIn {
	c := &conIn{file: f, reader: bufio.NewReader(f)}
	if h, err := syscall.GetStdHandle(std); err == nil && isConsoleHandle(h) {
		c.handle = h
		c.isCon = true
	}
	return c
}

// ReadLine reads one line without the trailing end-of-line characters.
func (c *conIn) ReadLine() (string, error) {
	if !c.isCon || !procOK(procReadConsoleW) {
		line, err := c.reader.ReadString('\n')
		if err != nil && line == "" {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	var buf [4096]uint16
	var read uint32
	r, _, callErr := procReadConsoleW.Call(
		uintptr(c.handle),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(unsafe.Pointer(&read)),
		0,
	)
	if r == 0 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return "", callErr
		}
		return "", io.EOF
	}
	if read == 0 {
		return "", io.EOF
	}
	return strings.TrimRight(string(utf16.Decode(buf[:read])), "\r\n"), nil
}

// oemToUTF8 converts text produced by Windows console tools (reg.exe,
// taskkill.exe, ...), which use the OEM code page (866 for Russian), to
// UTF-8, so that it can be written to the log and compared with constants.
func oemToUTF8(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	if !procOK(procGetOEMCP) || !procOK(procMultiByteToWideChar) || !procOK(procWideCharToMultiByte) {
		return string(b)
	}
	cp, _, _ := procGetOEMCP.Call()
	if cp == 65001 {
		return string(b)
	}
	n, _, _ := procMultiByteToWideChar.Call(cp, 0, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 0, 0)
	if n == 0 {
		return string(b)
	}
	w := make([]uint16, n)
	if r, _, _ := procMultiByteToWideChar.Call(cp, 0, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)),
		uintptr(unsafe.Pointer(&w[0])), n); r == 0 {
		return string(b)
	}
	m, _, _ := procWideCharToMultiByte.Call(65001, 0, uintptr(unsafe.Pointer(&w[0])), n, 0, 0, 0, 0)
	if m == 0 {
		return string(b)
	}
	out := make([]byte, m)
	if r, _, _ := procWideCharToMultiByte.Call(65001, 0, uintptr(unsafe.Pointer(&w[0])), n,
		uintptr(unsafe.Pointer(&out[0])), m, 0, 0); r == 0 {
		return string(b)
	}
	return string(out)
}

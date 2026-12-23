//go:build windows

package llama

import (
	"syscall"
	"unsafe"
)

var (
	modkernel32              = syscall.NewLazyDLL("kernel32.dll")
	procGlobalMemoryStatusEx = modkernel32.NewProc("GlobalMemoryStatusEx")
)

// memoryStatusEx mirrors the Win32 MEMORYSTATUSEX structure.
type memoryStatusEx struct {
	cbSize                  uint32
	dwMemoryLoad            uint32
	ullTotalPhys            uint64
	ullAvailPhys            uint64
	ullTotalPageFile        uint64
	ullAvailPageFile        uint64
	ullTotalVirtual         uint64
	ullAvailVirtual         uint64
	ullAvailExtendedVirtual uint64
}

// systemRAMMb returns total physical RAM in MB via GlobalMemoryStatusEx,
// or 0 if the call fails.
func systemRAMMb() int {
	m, ok := memoryStatus()
	if !ok {
		return 0
	}
	return int(m.ullTotalPhys / (1024 * 1024))
}

// availableRAMMb returns the physical memory that is free right now in MB,
// or 0 if the call fails.
func availableRAMMb() int {
	m, ok := memoryStatus()
	if !ok {
		return 0
	}
	return int(m.ullAvailPhys / (1024 * 1024))
}

func memoryStatus() (memoryStatusEx, bool) {
	var m memoryStatusEx
	m.cbSize = uint32(unsafe.Sizeof(m))
	r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m)))
	return m, r != 0
}

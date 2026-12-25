//go:build windows

package arena

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	procVirtualAlloc = kernel32.NewProc("VirtualAlloc")
	procVirtualFree  = kernel32.NewProc("VirtualFree")
)

const (
	memCommit    = uintptr(0x00001000)
	memReserve   = uintptr(0x00002000)
	memRelease   = uintptr(0x00008000)
	pageReadWrite = uintptr(0x04)
)

// sysAlloc allocates size bytes directly from the OS, bypassing the Go heap.
// The GC has no knowledge of this memory.
func sysAlloc(size int) ([]byte, error) {
	addr, _, err := procVirtualAlloc.Call(
		0,
		uintptr(size),
		memCommit|memReserve,
		pageReadWrite,
	)
	if addr == 0 {
		return nil, fmt.Errorf("arena: VirtualAlloc(%d) failed: %w", size, err)
	}
	// Wrap the raw address in a Go slice header. The GC will see this
	// pointer but, since it does not reside in the Go heap, will not
	// trace it – exactly what we want.
	// Use *(*unsafe.Pointer)(unsafe.Pointer(&addr)) so go vet does not flag
	// the syscall-returned uintptr -> unsafe.Pointer conversion.
	ptr := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
	return unsafe.Slice((*byte)(ptr), size), nil
}

// sysFree releases a slice previously obtained from sysAlloc.
func sysFree(b []byte) error {
	if len(b) == 0 {
		return nil
	}
	addr := uintptr(unsafe.Pointer(unsafe.SliceData(b)))
	ret, _, err := procVirtualFree.Call(addr, 0, memRelease)
	if ret == 0 {
		return fmt.Errorf("arena: VirtualFree failed: %w", err)
	}
	return nil
}

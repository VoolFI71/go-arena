//go:build linux || darwin || freebsd || openbsd || netbsd

package arena

import (
	"fmt"
	"syscall"
)

// sysAlloc allocates size bytes directly from the OS via anonymous mmap,
// bypassing the Go heap. The GC has no knowledge of this memory.
func sysAlloc(size int) ([]byte, error) {
	b, err := syscall.Mmap(
		-1, 0, size,
		syscall.PROT_READ|syscall.PROT_WRITE,
		syscall.MAP_ANON|syscall.MAP_PRIVATE,
	)
	if err != nil {
		return nil, fmt.Errorf("arena: mmap(%d) failed: %w", size, err)
	}
	return b, nil
}

// sysFree releases a slice previously obtained from sysAlloc.
func sysFree(b []byte) error {
	if err := syscall.Munmap(b); err != nil {
		return fmt.Errorf("arena: munmap failed: %w", err)
	}
	return nil
}

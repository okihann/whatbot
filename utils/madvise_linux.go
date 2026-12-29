//go:build linux

package utils

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// releaseReadOnlyPages advises the Linux kernel to drop clean file-backed
// .rodata pages belonging strictly to data from this process's resident set
// (RSS). Because embedded slices are backed by the executable on disk, any
// future read faults them back transparently.
func releaseReadOnlyPages(data []byte) {
	if len(data) == 0 {
		return
	}
	pageSize := uintptr(os.Getpagesize())
	if pageSize == 0 {
		return
	}
	start := uintptr(unsafe.Pointer(&data[0]))
	end := start + uintptr(len(data))

	// Align strictly inward so we never touch neighboring .rodata symbols.
	alignedStart := (start + pageSize - 1) &^ (pageSize - 1)
	alignedEnd := end &^ (pageSize - 1)
	if alignedEnd <= alignedStart {
		return
	}
	offset := int(alignedStart - start)
	length := int(alignedEnd - alignedStart)
	_ = syscall.Madvise(data[offset:offset+length], syscall.MADV_DONTNEED)
}

// readProcessRSSBytes returns the current process resident set size in bytes
// from /proc/self/statm on Linux (or 0 if unavailable).
func readProcessRSSBytes() uint64 {
	raw, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 2 {
		return 0
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return 0
	}
	return pages * uint64(os.Getpagesize())
}

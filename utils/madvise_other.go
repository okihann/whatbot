//go:build !linux

package utils

func releaseReadOnlyPages(_ []byte) {}

func readProcessRSSBytes() uint64 { return 0 }

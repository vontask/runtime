//go:build !linux

package channel

// limitUnsent has no counterpart on other systems, whose socket buffers stay small by default.
func limitUnsent(uintptr) {}

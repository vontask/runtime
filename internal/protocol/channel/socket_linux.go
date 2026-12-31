package channel

import "golang.org/x/sys/unix"

// unsent bounds what waits in the kernel, in bytes. Content that waits in this process instead can be overtaken by
// small frames.
const unsent = 128 << 10

func limitUnsent(descriptor uintptr) {
	_ = unix.SetsockoptInt(int(descriptor), unix.IPPROTO_TCP, unix.TCP_NOTSENT_LOWAT, unsent)
}

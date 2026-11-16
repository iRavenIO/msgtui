package main

import "golang.org/x/sys/unix"

// peerPIDOf asks the kernel which process holds the other end of a unix socket (0 when unknown).
func peerPIDOf(fd int) int {
	pid, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	if err != nil {
		return 0
	}
	return pid
}

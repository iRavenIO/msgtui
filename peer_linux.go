package main

import "golang.org/x/sys/unix"

// peerPIDOf asks the kernel which process holds the other end of a unix socket (0 when unknown).
func peerPIDOf(fd int) int {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return 0
	}
	return int(cred.Pid)
}

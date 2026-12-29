package shim

import "golang.org/x/sys/unix"

// Protect closes this process to others of the same user, and the solution is one. Without it, whether the
// solution can attach with ptrace, stop the shim and so escape the time limit, depends on a setting of the host.
// The programs that the shim starts are not affected.
func Protect() error { return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) }

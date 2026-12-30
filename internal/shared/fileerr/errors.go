// Package fileerr exposes platform error values without granting filesystem access.
package fileerr

import "syscall"

const (
	ENOTDIR   = syscall.ENOTDIR
	ELOOP     = syscall.ELOOP
	EISDIR    = syscall.EISDIR
	ENOTEMPTY = syscall.ENOTEMPTY
)

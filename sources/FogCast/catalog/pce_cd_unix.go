//go:build unix

package catalog

import "syscall"

const pceOpenNonblock = syscall.O_NONBLOCK

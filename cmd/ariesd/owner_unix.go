//go:build unix

package main

import (
	"io/fs"
	"os"
	"syscall"
)

// ownedBySelf reports whether the process's user owns the file fi
// describes.
func ownedBySelf(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int64(st.Uid) == int64(os.Getuid())
}

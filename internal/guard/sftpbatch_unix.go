//go:build unix

package guard

import "syscall"

// openNonblock opens a FIFO swapped in for a batch file without waiting
// for a writer, so that sftpBatchFile's check of it cannot hang.
const openNonblock = syscall.O_NONBLOCK

// Package exectest writes programs that a test then runs.
//
// A test that writes a program and runs it, beside other tests that start
// processes, can fail with "text file busy" (ETXTBSY): a fork in another
// goroutine, at the moment the program is still open for writing, gives
// the child a copy of that descriptor, which it keeps until it calls exec,
// and Linux refuses to run a file anything holds open for writing
// (golang/go#22315). Writing to a temporary name and renaming it into
// place does not help, since the child's copy is of the same file.
package exectest

import (
	"os"
	"syscall"
)

// WriteFile is os.WriteFile for a program the process will run: it holds
// syscall.ForkLock for reading while the file is open, so that no process
// this one starts meanwhile inherits the descriptor. The standard library
// forks only while holding ForkLock for writing.
func WriteFile(name string, data []byte, perm os.FileMode) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(name, data, perm)
}

//go:build !unix

package gitx

import "os/exec"

// ownGroup leaves cmd as it is off Unix: the context's end kills git
// alone, and WaitDelay bounds the wait for what it started.
func ownGroup(*exec.Cmd) {}

//go:build !unix

package main

import "io/fs"

// ownedBySelf accepts every file where the system has no owner by uid;
// `ariesd secrets copy` is for a Linux pod.
func ownedBySelf(fs.FileInfo) bool { return true }

//go:build !linux && !darwin && !windows

package client

// ancestryHelper does nothing where the walk does not run.
func ancestryHelper() {}

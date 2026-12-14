//go:build !linux && !darwin && !windows

package client

import "errors"

// ancestorReader reads nothing where aries knows no process table: the
// walk stops at once and decides nothing.
func ancestorReader() func(int) (ancestorProc, error) {
	return func(int) (ancestorProc, error) { return ancestorProc{}, errors.New("no process table") }
}

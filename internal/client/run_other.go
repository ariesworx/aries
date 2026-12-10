//go:build !linux && !darwin && !windows

package client

import "errors"

func stdGetppid() int { return 0 }

func platformBoot() string { return "0" }

func readProc(int) (procSnap, error) {
	return procSnap{}, errors.New("no process table")
}

package main

import (
	"os"
	"syscall"
)

// flockExclusive takes the advisory lock a running `luka backup pull` holds.
func flockExclusive(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

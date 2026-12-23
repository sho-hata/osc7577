package osc7577

import (
	"fmt"
	"os"
)

// Process is what a terminal can learn about a running process.
type Process struct {
	PID    int
	Parent int
	// Start tells apart processes that had the same PID. Its unit depends on
	// the operating system.
	Start uint64
	// User is the effective user, in the form of os/user.User.Uid.
	User string
	// TTY is the device number of the controlling terminal, 0 without one.
	TTY uint64
	// Dir is the working directory, empty when it cannot be read.
	Dir string
}

// LookupProcess finds a running process. It returns an error wrapping
// [os.ErrProcessDone] when there is none, or when it has exited but was not
// waited for. It works on macOS and on Linux with /proc, and returns
// [errors.ErrUnsupported] elsewhere.
func LookupProcess(pid int) (Process, error) {
	if pid < 1 { // On macOS, 0 is the kernel.
		return Process{}, processDone(pid)
	}
	return lookupProcess(pid)
}

func processDone(pid int) error { return fmt.Errorf("osc7577: process %d: %w", pid, os.ErrProcessDone) }

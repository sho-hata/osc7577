package osc7577

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"syscall"
)

func lookupProcess(pid int) (Process, error) {
	dir := "/proc/" + strconv.Itoa(pid)
	stat, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return Process{}, lookupError(pid, err)
	}
	status, err := os.ReadFile(dir + "/status")
	if err != nil {
		return Process{}, lookupError(pid, err)
	}

	// The command name comes first, in parentheses, and can hold any
	// character. The fields after it start with the state, field 3 in proc(5).
	f := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	const state, ppid, ttyNr, startTime = 0, 1, 4, 19
	if len(f) <= startTime {
		return Process{}, fmt.Errorf("osc7577: process %d: unexpected %s/stat", pid, dir)
	}
	if s := f[state]; s == "Z" || s == "X" {
		return Process{}, processDone(pid)
	}
	p := Process{PID: pid}
	if p.Parent, err = strconv.Atoi(f[ppid]); err != nil {
		return Process{}, lookupError(pid, err)
	}
	if p.Start, err = strconv.ParseUint(f[startTime], 10, 64); err != nil {
		return Process{}, lookupError(pid, err)
	}
	// The kernel prints the device number as a signed int.
	tty, err := strconv.ParseInt(f[ttyNr], 10, 32)
	if err != nil {
		return Process{}, lookupError(pid, err)
	}
	p.TTY = uint64(uint32(tty))

	// "Uid:" is followed by the real, effective, saved and file system user.
	_, uids, _ := strings.Cut(string(status), "\nUid:")
	if f := strings.Fields(uids); len(f) > 1 {
		p.User = f[1]
	}
	p.Dir, _ = os.Readlink(dir + "/cwd")
	return p, nil
}

func lookupError(pid int, err error) error {
	// Reading a file of a process that exits in between returns ESRCH.
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
		if _, err := os.Stat("/proc/self/stat"); err != nil {
			return fmt.Errorf("osc7577: no /proc: %w", errors.ErrUnsupported)
		}
		return processDone(pid)
	}
	return fmt.Errorf("osc7577: process %d: %w", pid, err)
}

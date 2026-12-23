package osc7577

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strconv"
	"syscall"
	"unsafe"
)

// Sizes and offsets on 64-bit macOS, from struct kinfo_proc in <sys/sysctl.h>
// and struct proc_vnodepathinfo in <sys/proc_info.h>.
const (
	kinfoSize     = 648
	kinfoStartSec = 0
	kinfoStartUs  = 8
	kinfoState    = 36
	kinfoPID      = 40
	kinfoUser     = 420
	kinfoParent   = 560
	kinfoTTY      = 572

	vnodePathSize = 2352
	vnodePathDir  = 152
)

func lookupProcess(pid int) (Process, error) {
	const ctlKern, kernProc, kernProcPID = 1, 14, 1
	mib := [4]int32{ctlKern, kernProc, kernProcPID, int32(pid)}
	var buf [kinfoSize]byte
	n := uintptr(len(buf))
	_, _, e := syscall.Syscall6(syscall.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib)), uintptr(len(mib)),
		uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&n)), 0, 0)
	if e != 0 {
		return Process{}, fmt.Errorf("osc7577: process %d: %w", pid, e)
	}
	field := func(off int) uint32 { return binary.LittleEndian.Uint32(buf[off:]) }
	const zombie = 5
	if n < kinfoSize || int(field(kinfoPID)) != pid || buf[kinfoState] == zombie {
		return Process{}, processDone(pid)
	}
	p := Process{
		PID:    pid,
		Parent: int(field(kinfoParent)),
		Start:  binary.LittleEndian.Uint64(buf[kinfoStartSec:])*1e6 + uint64(field(kinfoStartUs)),
		User:   strconv.FormatUint(uint64(field(kinfoUser)), 10),
		Dir:    processDir(pid),
	}
	if tty := field(kinfoTTY); tty != 0xffffffff {
		p.TTY = uint64(tty)
	}
	return p, nil
}

func processDir(pid int) string {
	const (
		pidInfo      = 2 // PROC_INFO_CALL_PIDINFO
		vnodePathPID = 9 // PROC_PIDVNODEPATHINFO
	)
	var buf [vnodePathSize]byte
	_, _, e := syscall.Syscall6(syscall.SYS_PROC_INFO, pidInfo, uintptr(pid), vnodePathPID, 0,
		uintptr(unsafe.Pointer(&buf)), uintptr(len(buf)))
	if e != 0 {
		return ""
	}
	dir, _, _ := bytes.Cut(buf[vnodePathDir:], []byte{0})
	return string(dir)
}

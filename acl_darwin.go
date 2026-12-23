package osc7577

import (
	"os"
	"syscall"
)

// removeACL drops the access control list that a new file inherits from its
// directory. It can let in other users in spite of mode 0600.
func removeACL(f *os.File) error {
	const (
		noID          = 1<<32 - 101 // KAUTH_UID_NONE, KAUTH_GID_NONE
		removeFilesec = 1           // _FILESEC_REMOVE_ACL
	)
	_, _, e := syscall.Syscall6(syscall.SYS_FCHMOD_EXTENDED, f.Fd(), noID, noID, 0o600, removeFilesec, 0)
	if e != 0 {
		return os.NewSyscallError("fchmod_extended", e)
	}
	return nil
}

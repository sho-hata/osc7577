package osc7577

import (
	"os"
	"os/user"
	"syscall"
	"unsafe"
)

func currentUser() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return u.Uid, nil
}

// isElevated returns true when it cannot tell.
func isElevated() bool {
	t, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return true
	}
	defer t.Close()
	var elevation, n uint32
	err = syscall.GetTokenInformation(t, syscall.TokenElevation,
		(*byte)(unsafe.Pointer(&elevation)), uint32(unsafe.Sizeof(elevation)), &n)
	return err != nil || elevation != 0
}

func openPrivate(path string) (*os.File, error) { return os.Open(path) }

func checkPrivateDir(string) error { return nil }

//go:build unix

package osc7577

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

func currentUser() (string, error) { return strconv.Itoa(os.Geteuid()), nil }

func isElevated() bool { return os.Geteuid() == 0 || os.Geteuid() != os.Getuid() }

// openPrivate opens a file that no other user can read or change. It checks
// the open file and not the path, which could lead to another file by then.
func openPrivate(path string) (*os.File, error) {
	// O_NONBLOCK, because opening a FIFO would wait for a writer.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 || int(st.Uid) != os.Geteuid() {
		f.Close()
		return nil, fmt.Errorf("%w: %s", ErrInsecure, path)
	}
	if err := checkPrivateDir(filepath.Dir(path)); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// checkPrivateDir makes sure that no other user can rename a file in dir. That
// is enough to bring back an old record file, which passes every other check.
func checkPrivateDir(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	owned := ok && (st.Uid == 0 || int(st.Uid) == os.Geteuid())
	if !owned || fi.Mode().Perm()&0o022 != 0 && fi.Mode()&os.ModeSticky == 0 {
		return fmt.Errorf("%w: directory %s", ErrInsecure, dir)
	}
	return nil
}

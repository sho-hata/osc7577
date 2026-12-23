package restore_test

import (
	"os"
	"strconv"
	"syscall"
	"testing"
	"unsafe"
)

// openPTY opens a pseudo-terminal without cgo, the way posix_openpt, unlockpt
// and ptsname do on Linux.
func openPTY(t *testing.T) (primary, replica *os.File) {
	t.Helper()
	primary, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	var unlock int32
	ioctl(t, primary, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock))
	var n uint32
	ioctl(t, primary, syscall.TIOCGPTN, unsafe.Pointer(&n))
	return primary, openReplica(t, "/dev/pts/"+strconv.Itoa(int(n)))
}

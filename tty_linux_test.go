package osc7577

import (
	"os"
	"strconv"
	"syscall"
	"testing"
	"unsafe"
)

// openTTY opens a pseudo-terminal the way posix_openpt, unlockpt and ptsname
// do on Linux.
func openTTY(t *testing.T) *os.File {
	t.Helper()
	primary, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Cleanup(func() { primary.Close() })
	var unlock int32
	ioctl(t, primary, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock))
	var n uint32
	ioctl(t, primary, syscall.TIOCGPTN, unsafe.Pointer(&n))
	return openReplica(t, "/dev/pts/"+strconv.Itoa(int(n)))
}

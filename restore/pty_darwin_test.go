package restore_test

import (
	"bytes"
	"os"
	"testing"
	"unsafe"
)

// openPTY opens a pseudo-terminal without cgo, the way posix_openpt, grantpt,
// unlockpt and ptsname do on macOS.
func openPTY(t *testing.T) (primary, replica *os.File) {
	t.Helper()
	const (
		tiocptygrant = 0x20007454
		tiocptyunlk  = 0x20007452
		tiocptygname = 0x40807453
	)
	primary, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	ioctl(t, primary, tiocptygrant, nil)
	ioctl(t, primary, tiocptyunlk, nil)
	var name [128]byte
	ioctl(t, primary, tiocptygname, unsafe.Pointer(&name))
	return primary, openReplica(t, string(name[:bytes.IndexByte(name[:], 0)]))
}

package osc7577

import (
	"bytes"
	"os"
	"testing"
	"unsafe"
)

// openTTY opens a pseudo-terminal the way posix_openpt, grantpt, unlockpt and
// ptsname do on macOS.
func openTTY(t *testing.T) *os.File {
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
	t.Cleanup(func() { primary.Close() })
	ioctl(t, primary, tiocptygrant, nil)
	ioctl(t, primary, tiocptyunlk, nil)
	var name [128]byte
	ioctl(t, primary, tiocptygname, unsafe.Pointer(&name))
	return openReplica(t, string(name[:bytes.IndexByte(name[:], 0)]))
}

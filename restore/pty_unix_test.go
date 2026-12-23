//go:build darwin || linux

package restore_test

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func ioctl(t *testing.T, f *os.File, req uintptr, arg unsafe.Pointer) {
	t.Helper()
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, uintptr(arg)); e != 0 {
		t.Fatalf("ioctl %#x: %v", req, e)
	}
}

func openReplica(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.OpenFile(name, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	size := [4]uint16{24, 200}
	ioctl(t, f, syscall.TIOCSWINSZ, unsafe.Pointer(&size))
	return f
}

// patience is how long a test waits for a shell on a busy machine.
const patience = 30 * time.Second

// terminal is the terminal end of a pseudo-terminal.
type terminal struct {
	t       *testing.T
	primary *os.File
	wait    func() error // for the first process; see exited

	mu   sync.Mutex
	out  []byte
	read int // how much of out expect has gone past
}

func startTerminal(t *testing.T, cmd *exec.Cmd) *terminal {
	t.Helper()
	primary, replica := openPTY(t)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = replica, replica, replica
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	err := cmd.Start()
	replica.Close()
	if err != nil {
		primary.Close()
		t.Fatal(err)
	}
	term := &terminal{t: t, primary: primary, wait: sync.OnceValue(cmd.Wait)}
	go term.receive()
	t.Cleanup(func() {
		cmd.Process.Kill()
		term.wait()
		primary.Close()
	})
	return term
}

func (term *terminal) receive() {
	buf := make([]byte, 4096)
	answered := 0
	for {
		n, err := term.primary.Read(buf)
		if err != nil {
			return
		}
		term.mu.Lock()
		term.out = append(term.out, buf[:n]...)
		// fish waits for primary device attributes.
		asked := bytes.Count(term.out, []byte("\x1b[c")) + bytes.Count(term.out, []byte("\x1b[0c"))
		term.mu.Unlock()
		for ; answered < asked; answered++ {
			term.primary.WriteString("\x1b[?62c")
		}
	}
}

func (term *terminal) send(s string) {
	term.t.Helper()
	if _, err := term.primary.WriteString(s); err != nil {
		term.t.Fatal(err)
	}
}

// expect waits for s in the output that follows the last match.
func (term *terminal) expect(s string) {
	term.t.Helper()
	for end := time.Now().Add(patience); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		term.mu.Lock()
		i := bytes.Index(term.out[term.read:], []byte(s))
		if i >= 0 {
			term.read += i + len(s)
		}
		term.mu.Unlock()
		if i >= 0 {
			return
		}
	}
	term.t.Fatalf("no %q on the terminal, which shows\n%s", s, term.output())
}

func (term *terminal) exited() error {
	term.t.Helper()
	done := make(chan error, 1)
	go func() { done <- term.wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(patience):
		term.t.Fatalf("the first process is still running, and the terminal shows\n%s", term.output())
		return nil
	}
}

// output is everything so far, with escape sequences made visible.
func (term *terminal) output() string {
	term.mu.Lock()
	defer term.mu.Unlock()
	return strings.NewReplacer("\x1b", "^[", "\r", "").Replace(string(term.out))
}

//go:build darwin || linux

package osc7577

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

const childEnv = "OSC7577_TEST_CHILD"

// TestChild is the program that startChild starts.
func TestChild(t *testing.T) {
	if os.Getenv(childEnv) == "" {
		t.Skip("only for startChild")
	}
	time.Sleep(time.Minute)
}

// startChild starts a program that outlives the test. Its name would confuse a
// reader of /proc/PID/stat that splits at the first parenthesis or space.
func startChild(t *testing.T, set func(*exec.Cmd)) *exec.Cmd {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(t.TempDir(), "a) Z 1 (b")
	if err := os.Symlink(self, name); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(name, "-test.run=^TestChild$")
	cmd.Env = append(os.Environ(), childEnv+"=1")
	set(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	return cmd
}

func lookup(t *testing.T, pid int) Process {
	t.Helper()
	p, err := LookupProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLookupProcess(t *testing.T) {
	// The kernel reports the directory without symbolic links, and on macOS
	// the temporary directory is below one.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	child := startChild(t, func(c *exec.Cmd) {
		c.Dir = dir
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	}).Process.Pid

	got := lookup(t, child)
	want := Process{
		PID: child, Parent: os.Getpid(), Start: got.Start,
		User: strconv.Itoa(os.Geteuid()), Dir: dir,
	}
	if got != want {
		t.Errorf("child\n got %+v\nwant %+v", got, want)
	}

	self := lookup(t, os.Getpid())
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if wd, err = filepath.EvalSymlinks(wd); err != nil {
		t.Fatal(err)
	}
	if self.PID != os.Getpid() || self.Parent != os.Getppid() || self.Dir != wd {
		t.Errorf("self = %+v, want pid %d, parent %d, dir %s", self, os.Getpid(), os.Getppid(), wd)
	}
}

func TestLookupProcessStart(t *testing.T) {
	first := startChild(t, func(*exec.Cmd) {}).Process.Pid
	start := lookup(t, first).Start
	// Linux counts in steps of 10 ms.
	time.Sleep(50 * time.Millisecond)
	second := startChild(t, func(*exec.Cmd) {}).Process.Pid
	if again := lookup(t, first).Start; again != start {
		t.Errorf("start of one process = %d, then %d", start, again)
	}
	if later := lookup(t, second).Start; later <= start {
		t.Errorf("start of a later process = %d, want more than %d", later, start)
	}
}

func TestLookupProcessTTY(t *testing.T) {
	tty := openTTY(t)
	child := startChild(t, func(c *exec.Cmd) {
		c.Stdin = tty
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	}).Process.Pid
	fi, err := tty.Stat()
	if err != nil {
		t.Fatal(err)
	}
	want := uint64(fi.Sys().(*syscall.Stat_t).Rdev)
	if got := lookup(t, child).TTY; got != want {
		t.Errorf("TTY = %#x, want %#x", got, want)
	}
}

func TestLookupProcessGone(t *testing.T) {
	cmd := startChild(t, func(*exec.Cmd) {})
	pid := cmd.Process.Pid
	lookup(t, pid)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var err error
	for deadline := time.Now().Add(10 * time.Second); err == nil && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
		_, err = LookupProcess(pid)
	}
	if kerr := syscall.Kill(pid, 0); kerr != nil {
		t.Fatalf("the child is not a zombie: %v", kerr)
	}
	if !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("before Wait: err = %v, want ErrProcessDone", err)
	}
	cmd.Wait()
	for _, pid := range []int{pid, 0, -1} {
		if _, err := LookupProcess(pid); !errors.Is(err, os.ErrProcessDone) {
			t.Errorf("pid %d: err = %v, want ErrProcessDone", pid, err)
		}
	}
}

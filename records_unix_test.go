//go:build darwin || linux

package osc7577

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestLoadRecordsRefusesSpecialFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, fifo} {
		got := make(chan error, 1)
		go func() {
			_, err := LoadRecords(path)
			got <- err
		}()
		select {
		case err := <-got:
			if !errors.Is(err, ErrInsecure) {
				t.Errorf("%s: err = %v, want ErrInsecure", path, err)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%s: LoadRecords blocks", path)
		}
	}
}

func TestLoadRecordsRefusesFileOfAnotherUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can give a file away")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "records")
	if err := SaveRecords(path, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRecords(path); err != nil {
		t.Fatalf("own file: %v", err)
	}
	if err := os.Chown(path, 1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRecords(path); !errors.Is(err, ErrInsecure) {
		t.Errorf("err = %v, want ErrInsecure", err)
	}
}

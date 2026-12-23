package osc7577

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveRecordsRemovesInheritedACL(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("/bin/chmod", "+a", "everyone allow read,write,file_inherit", dir).CombinedOutput(); err != nil {
		t.Fatalf("chmod: %v: %s", err, out)
	}
	path := filepath.Join(dir, "records")
	if err := SaveRecords(path, nil); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/bin/ls", "-le", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "allow") {
		t.Errorf("another user can read the file:\n%s", out)
	}
	if _, err := LoadRecords(path); err != nil {
		t.Error(err)
	}
}

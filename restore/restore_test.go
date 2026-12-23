package restore_test

import (
	"errors"
	"runtime"
	"slices"
	"testing"

	"github.com/sho-hata/osc7577"
	"github.com/sho-hata/osc7577/restore"
)

func TestCommandUnsupportedShell(t *testing.T) {
	for _, tt := range []struct {
		shell string
		first bool
	}{
		{"/bin/sh", false},
		{"/bin/dash", false},
		{"/bin/ksh", false},
		{"/bin/tcsh", false},
		{"/bin/tcsh", true},
		{"/usr/local/bin/nu", true},
		{"", true},
	} {
		rec := osc7577.Record{Argv: []string{"vi"}, First: tt.first}
		if _, err := restore.Command(tt.shell, rec, "/", nil); !errors.Is(err, restore.ErrShell) {
			t.Errorf("Command(%q) with First %v: err = %v, want ErrShell", tt.shell, tt.first, err)
		}
	}
}

// The environment of the terminal can have a token that must not be passed on.
func TestCommandEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no shell")
	}
	t.Setenv(osc7577.TokenEnv, "from-another-terminal")
	cmd, err := restore.Command("/bin/bash", osc7577.Record{Argv: []string{"vi"}}, "/", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cmd.Close()
	if env := cmd.Environ(); slices.Contains(env, osc7577.TokenEnv+"=from-another-terminal") {
		t.Error("the shell gets the environment of the terminal")
	}
}

func TestCommandInvalidRecord(t *testing.T) {
	want := osc7577.ErrInvalid
	if runtime.GOOS == "windows" {
		want = restore.ErrShell
	}
	for _, argv := range [][]string{
		nil,
		{""},
		{"-c", "vi"},
		{"./run.sh"},
		{"bin/vi"},
		{"vi", "a\nb"},
		{"vi", "a\x00b"},
		{"vi", "a\u0085b"},
	} {
		if _, err := restore.Command("/bin/zsh", osc7577.Record{Argv: argv}, "/", nil); !errors.Is(err, want) {
			t.Errorf("Command for %q: err = %v, want %v", argv, err, want)
		}
	}
	for _, dir := range []string{"src", "/a\nb"} {
		if _, err := restore.Command("/bin/zsh", osc7577.Record{Argv: []string{"vi"}}, dir, nil); !errors.Is(err, want) {
			t.Errorf("Command in %q: err = %v, want %v", dir, err, want)
		}
	}
}

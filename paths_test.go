package osc7577

import "testing"

func TestWindowsPaths(t *testing.T) {
	const (
		absolute = "absolute"
		bare     = "bare name"
		neither  = "neither"
	)
	for path, want := range map[string]string{
		`C:\Users\me\code`:     absolute,
		`C:/Users/me/code`:     absolute,
		`z:\`:                  absolute,
		`\\server\share\code`:  absolute,
		`\\server\share`:       absolute,
		`//server/share/code`:  absolute,
		`nvim`:                 bare,
		`nvim.exe`:             bare,
		`\code`:                neither,
		`/code`:                neither,
		`C:code`:               neither,
		`C:`:                   neither,
		`/C:/Users/me/code`:    neither,
		`\\server`:             neither,
		`\\server\`:            neither,
		`\\\server\share`:      neither,
		`\\server\\share\code`: neither,
		`1:\code`:              neither,
		`.\run.bat`:            neither,
		`bin/run`:              neither,
		`..`:                   bare,
	} {
		got := neither
		switch abs, name := isAbsWindows(path), isBareNameWindows(path); {
		case abs && name:
			got = "both"
		case abs:
			got = absolute
		case name:
			got = bare
		}
		if got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
}

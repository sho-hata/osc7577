package restore

import (
	_ "embed"
	"path/filepath"
	"slices"
	"strings"
)

// start is how to start a shell so that it runs the launcher once its startup
// files are done.
type start struct {
	args  []string
	env   []string          // added to the environment
	files map[string]string // written to the directory of the Cmd
}

// shells has an entry for each supported shell, by the name of its program. A
// shell without a hook for its first prompt has no job.
var shells = map[string]struct {
	first, job func(dir string, env []string) start
}{
	"zsh":  {first: first(posixFirst), job: zshJob},
	"bash": {first: first(bashFirst), job: bashJob},
	"fish": {first: first(fishFirst), job: fishJob},
	"sh":   {first: first(posixFirst)},
	"dash": {first: first(posixFirst)},
	"ash":  {first: first(posixFirst)},
	"ksh":  {first: first(posixFirst)},
	"mksh": {first: first(posixFirst)},
}

// dirEnv has the directory of the Cmd, for shells that offer nothing better.
// Arguments after -c do not work: a startup file can change them with set. The
// code that reads the variable also removes it.
const dirEnv = "OSC7577_RESUME_DIR"

const (
	// ksh 93u+m refuses the first exec while a startup file has a job in the
	// background, so there is a second.
	posixFirst = `set -- "$OSC7577_RESUME_DIR"
unset OSC7577_RESUME_DIR
exec /bin/sh "$1/launch" "$1"
exec /bin/sh "$1/launch" "$1"`

	// Exported functions get lost in dash, and in other shells they can
	// replace read or rm. With -p, bash passes them on and does not use them.
	bashFirst = `set -- "$OSC7577_RESUME_DIR"
unset OSC7577_RESUME_DIR
exec "$BASH" -p "$1/launch" "$1"`

	fishFirst = `set -l __osc7577_dir $OSC7577_RESUME_DIR
set -e OSC7577_RESUME_DIR
exec /bin/sh $__osc7577_dir/launch $__osc7577_dir`
)

func first(text string) func(string, []string) start {
	return func(dir string, _ []string) start {
		return start{
			args: []string{"-l", "-i", "-c", text},
			env:  []string{dirEnv + "=" + dir},
		}
	}
}

//go:embed zshenv.zsh
var zshenv string

// zshJob moves .zshenv, the first file of the user that zsh reads, and lets it
// put ZDOTDIR back. The user's value is in a file and not in a variable: when
// /etc/zshenv sets ZDOTDIR, no code of ours runs that could remove one.
func zshJob(dir string, env []string) start {
	files := map[string]string{".zshenv": zshenv}
	for _, kv := range slices.Backward(env) {
		if v, ok := strings.CutPrefix(kv, "ZDOTDIR="); ok {
			files["zdotdir"] = v + "\x00"
			break
		}
	}
	return start{
		args:  []string{"-l", "-i"},
		env:   []string{"ZDOTDIR=" + dir},
		files: files,
	}
}

//go:embed bashrc.bash
var bashrc string

func bashJob(dir string, _ []string) start {
	return start{
		args:  []string{"--rcfile", filepath.Join(dir, "bashrc"), "-i"},
		files: map[string]string{"bashrc": bashrc},
	}
}

//go:embed init.fish
var fishInit string

func fishJob(dir string, _ []string) start {
	return start{
		args: []string{"-l", "-i", "-C", fishInit},
		env:  []string{dirEnv + "=" + dir},
	}
}

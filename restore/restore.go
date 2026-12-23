// Package restore runs the command of an OSC 7577 record in the environment of
// the user's shell.
package restore

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/sho-hata/osc7577"
)

// ErrShell means that the package cannot run a job in this shell. The terminal
// can set First on the record to run the command without a shell above it, or
// not resume it.
var ErrShell = errors.New("restore: unsupported shell")

// Cmd is a shell that resumes one record. Give it the pseudo-terminal through
// the fields of [exec.Cmd], then start it.
type Cmd struct {
	*exec.Cmd
	tmp string
}

//go:embed launch.sh
var launcher string

// Command returns a login shell that runs the command of rec after its startup
// files. With rec.First the command replaces the shell. Otherwise it is the
// foreground job of the interactive shell, started at its first prompt.
//
// The shell starts in dir, normally from [osc7577.Record.StartDir], and the
// command runs there even if a startup file changes the directory. If dir is
// gone by then, the command does not run. env is the environment of the shell
// and should come from [osc7577.Token.Environ]. If env is nil, it is empty.
//
// Command does not check rec.User. [osc7577.LoadRecords] leaves out the records
// of other users, and a terminal that stores them in its own way has to do the
// same.
//
// Command returns an error wrapping [ErrShell] or, for a command or a dir that
// no report can have, [osc7577.ErrInvalid].
func Command(shell string, rec osc7577.Record, dir string, env []string) (*Cmd, error) {
	how := shells[filepath.Base(shell)].job
	if rec.First {
		how = shells[filepath.Base(shell)].first
	}
	if how == nil || runtime.GOOS == "windows" {
		return nil, fmt.Errorf("%w: %s", ErrShell, shell)
	}
	// The launcher relies on these rules: it reads one argument per line, and
	// its exec takes a leading "-" as an option.
	if err := (osc7577.Command{Argv: rec.Argv, Dir: dir}).Validate(); err != nil {
		return nil, err
	}

	// The shell does not start in the directory of the terminal.
	tmp, err := filepath.Abs(os.TempDir())
	if err != nil {
		return nil, err
	}
	if tmp, err = os.MkdirTemp(tmp, "osc7577-"); err != nil {
		return nil, err
	}
	s := how(tmp, env)
	c := &Cmd{Cmd: exec.Command(shell, s.args...), tmp: tmp}
	c.Dir = dir
	// Never nil, which would stand for the environment of the terminal.
	c.Env = append(append([]string{}, env...), s.env...)
	files := map[string]string{
		"launch": launcher,
		"argv":   dir + "\n" + strings.Join(rec.Argv, "\n") + "\n",
	}
	maps.Copy(files, s.files)
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(tmp, name), []byte(text), 0o600); err != nil {
			c.Close()
			return nil, err
		}
	}
	return c, nil
}

// Owner waits until the shell starts the command and returns its PID, for
// [osc7577.Store.Adopt]. It does not notice that the shell exits early, so
// cancel ctx then. The PID is known right before the program is looked up on
// PATH: if there is no such program, the process exits at once.
func (c *Cmd) Owner(ctx context.Context) (int, error) {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		b, _ := os.ReadFile(filepath.Join(c.tmp, "pid"))
		// Without its newline the number is still being written.
		if s, ok := strings.CutSuffix(string(b), "\n"); ok {
			return strconv.Atoi(s)
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-tick.C:
		}
	}
}

// Close removes the temporary files. A command that has not started by then
// never runs. Call Close after the shell exits or after [Cmd.Owner] returns a
// PID, because a shell that is still starting would miss the user's startup
// files.
func (c *Cmd) Close() error { return os.RemoveAll(c.tmp) }

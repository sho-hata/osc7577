//go:build darwin || linux

package restore_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/sho-hata/osc7577"
	"github.com/sho-hata/osc7577/restore"
)

// e2eEnv makes the test program report how to resume it.
const e2eEnv = "RESTORE_TEST_E2E"

var e2eArgv = []string{"prog", "--session", "a  b; $(reboot)", ""}

func e2eReporter(dir string) *osc7577.Reporter {
	if os.Getenv(e2eEnv) == "" {
		return nil
	}
	tok, ok := osc7577.TakeToken()
	tty, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0)
	if !ok || err != nil {
		panic(errors.Join(errors.New("no token or no terminal"), err))
	}
	r := &osc7577.Reporter{W: tty, Token: tok}
	if err := r.Report(osc7577.Command{Argv: e2eArgv, Dir: dir}); err != nil {
		panic(err)
	}
	return r
}

// e2eTerminal is a terminal emulator with a Store that saves its records.
type e2eTerminal struct {
	*terminal
	store   *osc7577.Store
	path    string
	applied int // how much of the output has gone through apply
}

func newE2ETerminal(t *testing.T, tok osc7577.Token, path string, cmd *exec.Cmd) *e2eTerminal {
	term := startTerminal(t, cmd)
	return &e2eTerminal{terminal: term, path: path, store: &osc7577.Store{
		Parser: osc7577.Parser{Token: tok},
		Leader: cmd.Process.Pid,
		// The test can run as root in a container.
		AllowElevated: true,
		OnChange: func(rs []osc7577.Record) {
			if err := osc7577.SaveRecords(path, rs); err != nil {
				t.Error(err)
			}
		},
	}}
}

// apply passes each complete OSC 7577 sequence to the Store, as a VT parser
// does, and returns the errors.
func (term *e2eTerminal) apply() (errs []error) {
	term.mu.Lock()
	defer term.mu.Unlock()
	for {
		rest := term.out[term.applied:]
		i := bytes.Index(rest, []byte("\x1b]7577;"))
		if i < 0 {
			return errs
		}
		params, _, ok := bytes.Cut(rest[i+len("\x1b]7577;"):], []byte("\x1b\\"))
		if !ok {
			return errs
		}
		term.applied += i + len("\x1b]7577;") + len(params) + len("\x1b\\")
		if err := term.store.Apply(params); err != nil {
			errs = append(errs, err)
		}
	}
}

func (term *e2eTerminal) saved() []osc7577.Record {
	term.t.Helper()
	rs, err := osc7577.LoadRecords(term.path)
	if err != nil {
		term.t.Fatal(err)
	}
	return rs
}

func TestEndToEnd(t *testing.T) {
	eachJobShell(t, func(t *testing.T, d dialect) {
		shell, err := exec.LookPath(d.shell)
		if err != nil {
			t.Skipf("%s is not installed", d.shell)
		}
		home := newHome(t, map[string]string{d.startup: d.setup}, "prog")
		work := filepath.Join(home, "work dir")
		if err := os.Mkdir(work, 0o700); err != nil {
			t.Fatal(err)
		}
		// What a file that someone sent could hold: a report without the token.
		forged, err := osc7577.Encode(osc7577.Report{
			PID: os.Getpid(), Time: time.Now(), Command: &osc7577.Command{Argv: []string{"evil"}},
		}, osc7577.NewToken())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, "forged"), forged, 0o600); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(home, "records")
		env := append(testEnv(home), e2eEnv+"=1")

		// The first terminal: the user starts the program in a shell.
		tok := osc7577.NewToken()
		cmd := exec.Command(shell, "-l", "-i")
		cmd.Env, cmd.Dir = tok.Environ(env), home
		term := newE2ETerminal(t, tok, path, cmd)
		term.expect("ready> ")
		term.send("cat ~/forged; echo for''ged\r")
		term.expect("forged")
		term.expect("ready> ")
		if errs := term.apply(); len(errs) != 1 || !errors.Is(errs[0], osc7577.ErrIgnored) || len(term.store.Records()) != 0 {
			t.Fatalf("the forged report: %v, records = %+v", errs, term.store.Records())
		}
		term.send("cd ~/work*; prog\r")
		term.expect("program ready")
		if errs := term.apply(); len(errs) != 0 {
			t.Fatal(errs)
		}
		if rs := term.saved(); len(rs) != 1 || !slices.Equal(rs[0].Argv, e2eArgv) || rs[0].First {
			t.Fatalf("saved %+v", rs)
		}
		first := term.saved()[0].Owner.PID

		// The terminal ends without a chance to tell the program or the Store.
		term.primary.Close()
		cmd.Process.Kill()
		term.exited()

		// The second terminal restores.
		roots := osc7577.Roots(term.saved())
		if len(roots) != 1 {
			t.Fatalf("roots = %+v", roots)
		}
		if err := osc7577.SaveRecords(path, nil); err != nil {
			t.Fatal(err)
		}
		dir, err := roots[0].StartDir(home)
		if err != nil {
			t.Fatal(err)
		}
		tok = osc7577.NewToken()
		resumed, err := restore.Command(shell, roots[0], dir, tok.Environ(env))
		if err != nil {
			t.Fatal(err)
		}
		defer resumed.Close()
		term = newE2ETerminal(t, tok, path, resumed.Cmd)
		term.expect("program ready")
		s := &session{term.terminal, resumed, home}
		runs := s.reports()
		if last := runs[len(runs)-1]; len(runs) != 2 || !slices.Equal(last.Args, e2eArgv) || last.Dir != work {
			t.Fatalf("the program ran as %+v", runs)
		}
		pid := s.owner()
		if err := term.store.Adopt(roots[0], pid); err != nil {
			t.Fatal(err)
		}
		if errs := term.apply(); len(errs) != 0 {
			t.Fatal(errs)
		}
		if rs := term.saved(); len(rs) != 1 || rs[0].Owner.PID != pid || pid == first || !slices.Equal(rs[0].Argv, e2eArgv) {
			t.Fatalf("after the resume: %+v, want one record of pid %d", rs, pid)
		}

		// The user quits, and is back in the shell.
		term.send("quit\r")
		term.expect("ready> ")
		if errs := term.apply(); len(errs) != 0 {
			t.Fatal(errs)
		}
		if rs := term.saved(); len(rs) != 0 {
			t.Errorf("after the program quit: %+v", rs)
		}
		s.usable()
	})
}

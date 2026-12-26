//go:build darwin || linux

package restore_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sho-hata/osc7577"
	"github.com/sho-hata/osc7577/restore"
)

// reportEnv makes the test binary act as the program that is resumed. It names
// the file where each run leaves a line of JSON.
const reportEnv = "RESTORE_TEST_REPORT"

const token = "dummy-token-replace-me"

type report struct {
	PID  int
	Dir  string
	Args []string
	Env  []string
}

func (r report) getenv(name string) string {
	for _, kv := range r.Env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}

func TestMain(m *testing.M) {
	if path := os.Getenv(reportEnv); path != "" {
		program(path)
		return
	}
	os.Exit(run(m))
}

// run gives the tests a TMPDIR that breaks shell code without quotes.
func run(m *testing.M) int {
	top, err := os.MkdirTemp("", "restore-test-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(top)
	// On macOS it is below a symbolic link, and a shell can report both paths.
	if top, err = filepath.EvalSymlinks(top); err != nil {
		panic(err)
	}
	tmp := filepath.Join(top, `it's a "tmp" $HOME %x *`)
	if err := os.Mkdir(tmp, 0o700); err != nil {
		panic(err)
	}
	os.Setenv("TMPDIR", tmp)
	return m.Run()
}

func program(path string) {
	dir, _ := os.Getwd()
	line, err := json.Marshal(report{os.Getpid(), dir, os.Args, os.Environ()})
	if err != nil {
		panic(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	f.Write(append(line, '\n'))
	f.Close()

	cont := make(chan os.Signal, 1)
	signal.Notify(cont, syscall.SIGCONT)
	go func() {
		for range cont {
			fmt.Println("program continued")
		}
	}()
	reporter := e2eReporter(dir)
	fmt.Println("program ready")
	for in := bufio.NewScanner(os.Stdin); in.Scan() && in.Text() != "quit"; {
		fmt.Printf("program got <%s>\n", in.Text())
	}
	if reporter != nil {
		reporter.Clear()
	}
}

// dialect is how a test says things in one shell.
type dialect struct {
	shell   string
	startup string // the file that a login shell reads
	// setup has a prompt, a PATH with ~/bin, an exported variable and a
	// prompt hook that exports another one.
	setup    string
	question string // asks "name? " and exports ANSWER
	function string // NAME as a function
	dump     string // prints variables and functions
}

const posixSetup = `PS1='ready> '
export PATH="$HOME/bin:$PATH" FROM_STARTUP='a  b'
hook() { export FROM_HOOK=yes; }
`

var (
	zsh = dialect{
		shell:    "zsh",
		startup:  ".zshrc",
		setup:    posixSetup + "precmd_functions=(hook)\n",
		question: "read 'ANSWER?name? '\nexport ANSWER\n",
		function: "NAME() { echo WRONG; }\n",
		dump:     "{ env; set; functions; echo $precmd_functions; sched; }",
	}
	bash = dialect{
		shell:    "bash",
		startup:  ".bash_profile",
		setup:    posixSetup + "PROMPT_COMMAND=hook\n",
		question: "read -p 'name? ' ANSWER\nexport ANSWER\n",
		function: "NAME() { echo WRONG; }\n",
		dump:     "{ env; set; }",
	}
	fish = dialect{
		shell:   "fish",
		startup: ".config/fish/config.fish",
		setup: `function fish_prompt; echo -n 'ready> '; end
function fish_greeting; end
set -gx PATH $HOME/bin $PATH
set -gx FROM_STARTUP 'a  b'
function hook --on-event fish_prompt; set -gx FROM_HOOK yes; end
`,
		question: "read -gx -P 'name? ' ANSWER\n",
		function: "function NAME; echo WRONG; end\n",
		dump:     "begin; env; set; functions -a; end",
	}
)

func posix(shell string) dialect {
	return dialect{shell: shell, startup: ".profile", setup: posixSetup, function: "NAME() { echo WRONG; }\n"}
}

func eachJobShell(t *testing.T, test func(*testing.T, dialect)) {
	for _, d := range []dialect{zsh, bash, fish} {
		t.Run(d.shell, func(t *testing.T) { test(t, d) })
	}
}

func eachShell(t *testing.T, test func(*testing.T, dialect)) {
	eachJobShell(t, test)
	for _, shell := range []string{"sh", "dash", "ash", "ksh", "mksh"} {
		t.Run(shell, func(t *testing.T) { test(t, posix(shell)) })
	}
}

type session struct {
	*terminal
	cmd  *restore.Cmd
	home string
}

// newHome returns a home directory with files, each a startup file. The test
// program is in ~/bin under name.
func newHome(t *testing.T, files map[string]string, name string) string {
	t.Helper()
	home, err := os.MkdirTemp("", "home")
	if err != nil {
		t.Fatal(err)
	}
	// With this directory fish does not build completions in the background.
	for _, dir := range []string{"bin", ".local/share/fish/generated_completions"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range files {
		name = filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(home, "bin", name)); err != nil {
		t.Fatal(err)
	}
	return home
}

func testEnv(home string) []string {
	return []string{
		"HOME=" + home,
		"PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin",
		"TERM=xterm-256color",
		"LANG=C.UTF-8",
		reportEnv + "=" + filepath.Join(home, "report"),
		osc7577.TokenEnv + "=" + token,
		// With -race the program would take a second to exit.
		"GORACE=atexit_sleep_ms=0",
	}
}

// resume starts the shell of d in a new home directory with files. The program
// has the name that rec has for it.
func resume(t *testing.T, d dialect, rec osc7577.Record, files map[string]string, env ...string) *session {
	t.Helper()
	return resumeIn(t, d, rec, newHome(t, files, filepath.Base(rec.Argv[0])), "", env...)
}

// resumeIn makes the directory dir in home and resumes there.
func resumeIn(t *testing.T, d dialect, rec osc7577.Record, home, dir string, env ...string) *session {
	t.Helper()
	path, err := exec.LookPath(d.shell)
	if err != nil {
		t.Skipf("%s is not installed", d.shell)
	}
	dir = filepath.Join(home, dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd, err := restore.Command(path, rec, dir, append(testEnv(home), env...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Close() })
	return &session{startTerminal(t, cmd.Cmd), cmd, home}
}

func (s *session) reports() []report {
	s.t.Helper()
	b, err := os.ReadFile(filepath.Join(s.home, "report"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.t.Fatal(err)
	}
	var all []report
	for line := range strings.Lines(string(b)) {
		var r report
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			s.t.Fatal(err)
		}
		all = append(all, r)
	}
	return all
}

// started waits for the program and returns its only report.
func (s *session) started() report {
	s.t.Helper()
	s.expect("program ready")
	all := s.reports()
	if len(all) != 1 {
		s.t.Fatalf("the program ran %d times", len(all))
	}
	return all[0]
}

func (s *session) owner() int {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	pid, err := s.cmd.Owner(ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	return pid
}

func (s *session) usable() {
	s.t.Helper()
	s.send("echo still' 'here\r")
	s.expect("still here")
	s.expect("ready> ")
}

func (s *session) capture(command string) string {
	s.t.Helper()
	s.send(command + " >~/captured; echo cap''tured\r")
	s.expect("captured")
	s.expect("ready> ")
	b, err := os.ReadFile(filepath.Join(s.home, "captured"))
	if err != nil {
		s.t.Fatal(err)
	}
	return string(b)
}

var hostile = []string{
	"prog", "", "two  words", "$(reboot)", "`reboot`", "a; b", "a & b | c > d < e",
	`it's "quoted"`, `back\slash\n`, `\`, "-n", "--", "*", "~", "[a-z]?", "{a,b}", "!!",
	"#", "%s%%", "$HOME", "trailing ", " leading", "日本語 é ü", "",
}

func checkReport(t *testing.T, r report, argv []string) {
	t.Helper()
	if !slices.Equal(r.Args, argv) {
		t.Errorf("args = %q\nwant   %q", r.Args, argv)
	}
	if got := r.getenv("FROM_STARTUP"); got != "a  b" {
		t.Errorf("FROM_STARTUP = %q; want the value from the startup file", got)
	}
	if got := r.getenv(osc7577.TokenEnv); got != token {
		t.Errorf("%s = %q; the program needs it to report again", osc7577.TokenEnv, got)
	}
	if left := leftovers(r.Env); len(left) > 0 {
		t.Errorf("our variables reached the program: %q", left)
	}
}

// leftovers returns the lines of a shell's state that come from this package.
func leftovers(lines []string) []string {
	return slices.DeleteFunc(slices.Clone(lines), func(line string) bool {
		return strings.HasPrefix(line, osc7577.TokenEnv) || !strings.HasPrefix(line, "ZDOTDIR") &&
			!strings.Contains(strings.ToLower(line), "osc7577")
	})
}

func TestJob(t *testing.T) {
	eachJobShell(t, func(t *testing.T, d dialect) {
		s := resume(t, d, osc7577.Record{Argv: hostile}, map[string]string{d.startup: d.setup})
		r := s.started()
		checkReport(t, r, hostile)
		if got := r.getenv("FROM_HOOK"); got != "yes" {
			t.Errorf("FROM_HOOK = %q; want the value from the prompt hook", got)
		}
		if pid := s.owner(); pid != r.PID {
			t.Errorf("Owner = %d, but the program has PID %d", pid, r.PID)
		}
		if r.PID == s.cmd.Process.Pid {
			t.Error("the program replaced the shell")
		}
		if want := s.home; r.Dir != want {
			t.Errorf("the program runs in %q, want %q", r.Dir, want)
		}
	})
}

func TestStartupFileChangesDirectory(t *testing.T) {
	eachShell(t, func(t *testing.T, d dialect) {
		for _, first := range []bool{true, false} {
			if !first && !slices.Contains([]string{"zsh", "bash", "fish"}, d.shell) {
				continue
			}
			rec := osc7577.Record{Argv: []string{"prog"}, First: first}
			s := resume(t, d, rec, map[string]string{d.startup: d.setup + "cd /usr\n"})
			if got, want := s.started().Dir, s.home; got != want {
				t.Errorf("First %v: the program runs in %q, want %q", first, got, want)
			}
		}
	})
}

func TestDirectoryGoneDuringStartup(t *testing.T) {
	eachJobShell(t, func(t *testing.T, d dialect) {
		home := newHome(t, map[string]string{d.startup: d.setup + "cd /\nrm -r ~/work\n"}, "prog")
		s := resumeIn(t, d, osc7577.Record{Argv: []string{"prog"}}, home, "work")
		s.expect("ready> ")
		s.usable()
		if n := len(s.reports()); n != 0 {
			t.Errorf("the program ran %d times without its directory", n)
		}
	})
}

func TestRelativeTMPDIR(t *testing.T) {
	eachJobShell(t, func(t *testing.T, d dialect) {
		home := newHome(t, map[string]string{d.startup: d.setup}, "prog")
		if err := os.Mkdir(filepath.Join(home, "tmp"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Chdir(home)
		t.Setenv("TMPDIR", "tmp")
		argv := []string{"prog"}
		checkReport(t, resumeIn(t, d, osc7577.Record{Argv: argv}, home, "work").started(), argv)
	})
}

// /bin/sh runs the launcher, and in some systems it is bash.
func TestExportedCdFunction(t *testing.T) {
	eachJobShell(t, func(t *testing.T, d dialect) {
		s := resume(t, d, osc7577.Record{Argv: []string{"prog"}}, map[string]string{d.startup: d.setup + "cd /usr\n"},
			"BASH_FUNC_cd%%=() { echo WRONG; }")
		if got := s.started().Dir; got != s.home {
			t.Errorf("the program runs in %q, want %q", got, s.home)
		}
	})
}

// In these locales bash can join a byte of an argument with what follows it.
// macOS has them all. A system without them passes. The startup file sets them,
// because /etc/profile of Ubuntu replaces a locale that is not installed.
func TestLegacyLocale(t *testing.T) {
	argv := append([]string{"prog", "日", "ü", ""}, hostile[1:]...)
	eachShell(t, func(t *testing.T, d dialect) {
		for _, env := range []string{"LC_ALL=ja_JP.eucJP", "LANG=ko_KR.eucKR"} {
			startup := map[string]string{d.startup: d.setup + "export " + env + "\n"}
			s := resume(t, d, osc7577.Record{Argv: argv, First: d.dump == ""}, startup)
			r := s.started()
			checkReport(t, r, argv)
			for _, name := range []string{"LC_ALL", "LANG"} {
				want := slices.DeleteFunc(append(slices.Clone(s.cmd.Env), env), func(kv string) bool { return !strings.HasPrefix(kv, name+"=") })
				if len(want) == 0 {
					want = []string{name + "="}
				}
				if got := name + "=" + r.getenv(name); got != want[len(want)-1] {
					t.Errorf("the program has %s, want %s", got, want[len(want)-1])
				}
			}
		}
	})
}

// A command typed at the prompt is the reference for what the program gets.
func TestJobEnvironmentMatchesTypedCommand(t *testing.T) {
	eachJobShell(t, func(t *testing.T, d dialect) {
		s := resume(t, d, osc7577.Record{Argv: []string{"prog"}}, map[string]string{d.startup: d.setup})
		s.started()
		s.send("quit\n")
		s.expect("ready> ")
		s.send("prog\r")
		s.expect("program ready")
		all := s.reports()
		for i := range all {
			// _ is the path of the last command. bash 3.2, the /bin/sh of
			// macOS, starts without OLDPWD.
			all[i].Env = slices.DeleteFunc(all[i].Env, func(kv string) bool {
				return strings.HasPrefix(kv, "_=") || strings.HasPrefix(kv, "OLDPWD=")
			})
			slices.Sort(all[i].Env)
		}
		if !slices.Equal(all[0].Env, all[1].Env) {
			t.Errorf("resumed with %q\ntyped with   %q", all[0].Env, all[1].Env)
		}
	})
}

// shadows are startup files that offer the shell something else to run than
// the program of that name.
func shadows(d dialect) map[string]struct{ name, startup string } {
	return map[string]struct{ name, startup string }{
		"function": {"prog", strings.ReplaceAll(d.function, "NAME", "prog")},
		"alias":    {"prog", "alias prog='echo WRONG'\n"},
		"eval":     {"eval", ""},
		"test":     {"test", ""},
	}
}

func TestJobRunsTheProgramOnPath(t *testing.T) {
	eachJobShell(t, func(t *testing.T, d dialect) {
		for name, sh := range shadows(d) {
			t.Run(name, func(t *testing.T) {
				argv := []string{sh.name, "echo WRONG"}
				s := resume(t, d, osc7577.Record{Argv: argv}, map[string]string{d.startup: d.setup + sh.startup})
				checkReport(t, s.started(), argv)
			})
		}
	})
}

func TestJobControl(t *testing.T) {
	eachJobShell(t, func(t *testing.T, d dialect) {
		s := resume(t, d, osc7577.Record{Argv: []string{"prog"}}, map[string]string{d.startup: d.setup})
		s.started()
		s.send("one\n")
		s.expect("program got <one>")
		s.send("\x1a")
		s.expect("ready> ")
		s.usable()
		s.send("fg\r")
		s.expect("program continued")
		s.send("two\n")
		s.expect("program got <two>")
		s.send("\x03")
		s.expect("ready> ")
		s.usable()
	})
}

func TestJobRunsOnce(t *testing.T) {
	eachJobShell(t, func(t *testing.T, d dialect) {
		s := resume(t, d, osc7577.Record{Argv: []string{"prog"}}, map[string]string{
			d.startup: d.setup,
			".bashrc": ". ~/.bash_profile\n",
		})
		s.started()
		s.owner()
		// A terminal that crashes now never calls Close.
		temp := filepath.Join(filepath.Dir(s.home), "osc7577-*")
		if left, _ := filepath.Glob(filepath.Join(temp, "*")); len(left) != 1 {
			t.Errorf("files are left next to the PID: %q", left)
		}
		if left, _ := filepath.Glob(filepath.Join(temp, ".*")); len(left) > 0 {
			t.Errorf("hidden files are left: %q", left)
		}
		if err := s.cmd.Close(); err != nil {
			t.Error(err)
		}
		if left, _ := filepath.Glob(temp); len(left) > 0 {
			t.Errorf("temporary files are left: %q", left)
		}
		s.send("quit\n")
		s.expect("ready> ")
		s.usable()

		outer := s.capture(d.dump)
		s.send(d.shell + " -i\r")
		s.expect("ready> ")
		s.usable()
		for where, state := range map[string]string{"shell": outer, "nested shell": s.capture(d.dump)} {
			if left := leftovers(strings.Split(state, "\n")); len(left) > 0 {
				t.Errorf("left in the %s: %q", where, left)
			}
		}
		if n := len(s.reports()); n != 1 {
			t.Errorf("the program ran %d times", n)
		}
	})
}

// Something in a startup file, such as a multiplexer, can start the same shell
// again while the first one is still on its way.
func TestCommandRunsAtMostOnce(t *testing.T) {
	s := resume(t, posix("sh"), osc7577.Record{Argv: []string{"prog"}, First: true}, map[string]string{
		".profile": posixSetup + "echo 'name? '; read ANSWER\n",
	})
	shells := []*terminal{s.terminal}
	for range 9 {
		again := exec.Command(s.cmd.Path, s.cmd.Args[1:]...)
		again.Env, again.Dir = s.cmd.Env, s.cmd.Dir
		shells = append(shells, startTerminal(t, again))
	}
	for _, term := range shells {
		term.expect("name? ")
	}
	for _, term := range shells {
		term.send("blue\nquit\n")
	}
	for _, term := range shells {
		term.exited() // the ones that came too late fail
	}
	if n := len(s.reports()); n != 1 {
		t.Errorf("the program ran %d times", n)
	}
}

func TestJobWaitsForQuestion(t *testing.T) {
	type question struct {
		dialect
		name, ask string
	}
	questions := []question{
		{zsh, "zsh", zsh.question},
		{zsh, "zsh vared", "vared -p 'name? ' -c ANSWER\nexport ANSWER\n"},
		{zsh, "zsh select", "PROMPT3='name? '; select ANSWER in blue red; do break; done\nexport ANSWER\n"},
		{bash, "bash", bash.question},
		{fish, "fish", fish.question},
	}
	for _, q := range questions {
		t.Run(q.name, func(t *testing.T) {
			s := resume(t, q.dialect, osc7577.Record{Argv: []string{"prog"}}, map[string]string{q.startup: q.ask + strings.Replace(q.setup, "functions=(", "functions+=(", 1)})
			s.expect("name? ")
			// Long enough for an event that is due to fire too early.
			time.Sleep(200 * time.Millisecond)
			if n := len(s.reports()); n != 0 {
				t.Fatal("the program started before the startup file was done")
			}
			answer := "blue"
			if strings.Contains(q.ask, "select") {
				answer = "1"
			}
			s.send(answer + "\r")
			r := s.started()
			if got := r.getenv("ANSWER"); got != "blue" {
				t.Errorf("the startup file read %q, want the answer", got)
			}
			if got := r.getenv("FROM_HOOK"); got != "yes" {
				t.Errorf("FROM_HOOK = %q; want the value from the prompt hook", got)
			}
			s.send("quit\n")
			s.expect("ready> ")
			s.usable()
		})
	}
}

func TestCloseBeforePrompt(t *testing.T) {
	eachJobShell(t, func(t *testing.T, d dialect) {
		s := resume(t, d, osc7577.Record{Argv: []string{"prog"}}, map[string]string{d.startup: d.question + d.setup})
		s.expect("name? ")
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		if _, err := s.cmd.Owner(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Owner before the start: err = %v, want DeadlineExceeded", err)
		}
		if err := s.cmd.Close(); err != nil {
			t.Error(err)
		}
		s.send("blue\r")
		s.expect("ready> ")
		s.usable()
		if n := len(s.reports()); n != 0 {
			t.Error("the program ran after Close")
		}
		if out := s.output(); strings.Contains(out, "osc7577") {
			t.Errorf("the user sees our error:\n%s", out)
		}
	})
}

func TestJobProgramNotFound(t *testing.T) {
	eachJobShell(t, func(t *testing.T, d dialect) {
		s := resume(t, d, osc7577.Record{Argv: []string{"/no/such/program"}}, map[string]string{d.startup: d.setup})
		s.expect("/no/such/program")
		s.expect("ready> ")
		s.usable()
	})
}

func TestZshKeepsZDOTDIR(t *testing.T) {
	s := resume(t, zsh, osc7577.Record{Argv: []string{"prog"}}, map[string]string{
		"dir/.zshenv": "export FROM_ZSHENV=$ZDOTDIR\n",
		"dir/.zshrc":  zsh.setup,
	}, "ZDOTDIR=/wrong", "ZDOTDIR=./dir")
	r := s.started()
	for _, name := range []string{"ZDOTDIR", "FROM_ZSHENV"} {
		if got := r.getenv(name); got != "./dir" {
			t.Errorf("%s = %q, want the user's directory", name, got)
		}
	}
}

func TestFishJobControlMode(t *testing.T) {
	for name, key := range map[string]string{"suspended": "\x1a", "interrupted": "\x03", "done": "quit\n"} {
		t.Run(name, func(t *testing.T) {
			s := resume(t, fish, osc7577.Record{Argv: []string{"prog"}}, map[string]string{fish.startup: fish.setup})
			s.started()
			s.send(key)
			s.expect("ready> ")
			if got := s.capture("begin; status is-interactive-job-control; and echo default; end"); got != "default\n" {
				t.Error("fish is not in its default job control mode")
			}
		})
	}
}

func TestZshOptions(t *testing.T) {
	const (
		options = "setopt ksh_arrays sh_word_split no_unset glob_subst all_export prompt_subst extended_glob\n"
		vared   = "ANSWER=; vared -p 'name? ' ANSWER\n"
	)
	s := resume(t, zsh, osc7577.Record{Argv: hostile}, map[string]string{".zshrc": options + vared + strings.Replace(zsh.setup, "functions=(", "functions+=(", 1)})
	s.expect("name? ")
	s.send("blue\r")
	checkReport(t, s.started(), hostile)

	kept := func(when string) {
		t.Helper()
		if got := s.capture("[[ -o ksh_arrays && -o extended_glob ]] && echo kept"); got != "kept\n" {
			t.Errorf("the user's options are gone after the program was %s", when)
		}
	}
	s.send("\x1a")
	s.expect("ready> ")
	kept("suspended")
	if got := s.capture(`print -l "${precmd_functions[@]}"`); got != "hook\n" {
		t.Errorf("precmd_functions = %q, want only the user's hook", got)
	}
	s.send("fg\r")
	s.expect("program continued")
	s.send("\x03")
	s.expect("ready> ")
	kept("interrupted")
}

func TestBashOptions(t *testing.T) {
	const options = "set -a -u; shopt -s nullglob extglob\n"
	s := resume(t, bash, osc7577.Record{Argv: hostile}, map[string]string{".bash_profile": bash.setup + options})
	checkReport(t, s.started(), hostile)
}

func TestBashPromptCommand(t *testing.T) {
	path, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	// Hook libraries install themselves at the first prompt, around what is
	// already there.
	const wraps = `wrap() { hook; PROMPT_COMMAND="before; ${PROMPT_COMMAND#wrap?}; after"; }
before() { :; }
after() { :; }
PROMPT_COMMAND=wrap`
	for _, tt := range []struct {
		name, setup, want string
		array             bool
	}{
		{name: "none", setup: "export FROM_HOOK=yes", want: `declare -- PROMPT_COMMAND=""`},
		{name: "string", setup: "PROMPT_COMMAND='hook; '", want: `declare -- PROMPT_COMMAND="hook; "`},
		{name: "exported", setup: "export PROMPT_COMMAND=hook", want: `declare -x PROMPT_COMMAND="hook"`},
		{name: "wraps others", setup: wraps, want: `declare -- PROMPT_COMMAND="before; :; after"`},
		{name: "array", setup: "PROMPT_COMMAND=(: hook)", want: `declare -a PROMPT_COMMAND=([0]=":" [1]="hook" [2]=":")`, array: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.array && exec.Command(path, "-c", "((BASH_VERSINFO[0] * 100 + BASH_VERSINFO[1] >= 501))").Run() != nil {
				t.Skip("this bash runs only one PROMPT_COMMAND")
			}
			s := resume(t, bash, osc7577.Record{Argv: []string{"prog"}}, map[string]string{".bash_profile": posixSetup + "unset PROMPT_COMMAND\n" + tt.setup + "\n"})
			if got := s.started().getenv("FROM_HOOK"); got != "yes" {
				t.Errorf("FROM_HOOK = %q; want the value from the prompt hook", got)
			}
			s.send("quit\n")
			s.expect("ready> ")
			if got := strings.TrimSpace(s.capture("declare -p PROMPT_COMMAND")); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestBashLoginFiles(t *testing.T) {
	names := []string{".bash_profile", ".bash_login", ".profile"}
	for i, want := range names {
		t.Run(want, func(t *testing.T) {
			files := map[string]string{".bashrc": "export READ=.bashrc\n"}
			for _, name := range names[i:] {
				files[name] = bash.setup + "export READ=$READ" + name + "\n"
			}
			s := resume(t, bash, osc7577.Record{Argv: []string{"prog"}}, files)
			r := s.started()
			if got := r.getenv("READ"); got != want {
				t.Errorf("bash read %q, want %q", got, want)
			}
			// /etc/profile often sets PATH. A real login shell has the answer.
			login := exec.Command(s.cmd.Path, "-l", "-c", `echo "$PATH"`)
			login.Env = s.cmd.Env
			out, err := login.Output()
			if err != nil {
				t.Fatal(err)
			}
			if got, want := r.getenv("PATH"), strings.TrimSpace(string(out)); got != want {
				t.Errorf("PATH = %q\nwant   %q", got, want)
			}
		})
	}
}

// With set -e, a login shell survives a startup file whose last command fails.
func TestBashErrexit(t *testing.T) {
	argv := []string{"prog"}
	s := resume(t, bash, osc7577.Record{Argv: argv}, map[string]string{
		".bash_profile": bash.setup + "set -e\n[ -f ~/.nofile ] && . ~/.nofile\n",
	})
	checkReport(t, s.started(), argv)
	s.send("quit\n")
	s.expect("ready> ")
	s.usable()
}

// Programs that start bash scripts can depend on exported functions, and read
// and rm are words in the launcher.
func TestBashExportedFunctions(t *testing.T) {
	const functions = "read() { echo WRONG; }; rm() { echo WRONG; }; export -f read rm\n"
	for _, first := range []bool{false, true} {
		t.Run(fmt.Sprintf("First=%v", first), func(t *testing.T) {
			s := resume(t, bash, osc7577.Record{Argv: hostile, First: first}, map[string]string{".bash_profile": bash.setup + functions})
			r := s.started()
			checkReport(t, r, hostile)
			if !strings.Contains(strings.Join(r.Env, "\n"), "BASH_FUNC_read") {
				t.Error("the program did not get the exported functions")
			}
		})
	}
}

func TestFirst(t *testing.T) {
	eachShell(t, func(t *testing.T, d dialect) {
		// Neither changed parameters nor a job in the background may get in
		// the way.
		more := "sleep 2 &\n"
		if d.shell != "fish" {
			more += "set -- x y\n"
		}
		s := resume(t, d, osc7577.Record{Argv: hostile, First: true}, map[string]string{d.startup: d.setup + more})
		r := s.started()
		checkReport(t, r, hostile)
		if r.PID != s.cmd.Process.Pid {
			t.Errorf("the program has PID %d, but the first process is %d", r.PID, s.cmd.Process.Pid)
		}
		if pid := s.owner(); pid != r.PID {
			t.Errorf("Owner = %d, but the program has PID %d", pid, r.PID)
		}
		s.send("quit\n")
		if err := s.exited(); err != nil {
			t.Errorf("the terminal ended with %v", err)
		}
	})
}

func TestFirstRunsTheProgramOnPath(t *testing.T) {
	eachShell(t, func(t *testing.T, d dialect) {
		for name, sh := range shadows(d) {
			t.Run(name, func(t *testing.T) {
				argv := []string{sh.name, "echo WRONG"}
				s := resume(t, d, osc7577.Record{Argv: argv, First: true}, map[string]string{d.startup: d.setup + sh.startup})
				checkReport(t, s.started(), argv)
			})
		}
	})
}

func TestOwnerWithoutStart(t *testing.T) {
	cmd, err := restore.Command("/bin/bash", osc7577.Record{Argv: []string{"prog"}}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cmd.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cmd.Owner(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want Canceled", err)
	}
}

func TestTemporaryFilesArePrivate(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	cmd, err := restore.Command("/bin/zsh", osc7577.Record{Argv: []string{"prog", "secret"}}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cmd.Close()
	dirs, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "*"))
	if len(dirs) != 1 {
		t.Fatalf("Command made %q, want one directory", dirs)
	}
	fi, err := os.Stat(dirs[0])
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o700 {
		t.Errorf("the directory has mode %v, want 0700", perm)
	}
}

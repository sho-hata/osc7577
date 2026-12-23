package osc7577_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sho-hata/osc7577"
)

const (
	secret = "dummy-token-replace-me"
	opener = "\x1b]7577;"
	st     = "\x1b\\"
)

var now = time.Unix(1795543200, 0)

func token(t testing.TB) osc7577.Token {
	t.Helper()
	tok, err := osc7577.ParseToken(secret)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// sign completes a body the way the specification describes, without the
// package under test.
func sign(body string) []byte {
	sum := sha256.Sum256([]byte(body + ":" + secret))
	return []byte(body + ":mac=" + hex.EncodeToString(sum[:]))
}

func upperMAC(p string) string {
	body, mac, _ := strings.Cut(p, ":mac=")
	return body + ":mac=" + strings.ToUpper(mac)
}

func cutShort(p string) string { return p[:len(p)-1] }

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func params(t testing.TB, seq []byte) []byte {
	t.Helper()
	p, ok := bytes.CutPrefix(seq, []byte(opener))
	if ok {
		p, ok = bytes.CutSuffix(p, []byte(st))
	}
	if !ok {
		t.Fatalf("not an OSC 7577 sequence: %q", seq)
	}
	return p
}

// privateDir does not depend on the umask of whoever runs the tests.
func privateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func skipOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX paths")
	}
}

// The reports in the "Valid reports" and wrapper sections of the specification.
var specExamples = []struct {
	name   string
	body   string
	report osc7577.Report
}{
	{
		"neovim",
		"pid=74877:time=1795543200:argv=bnZpbQ==,LVM=,L2hvbWUvdXNlci8ubG9jYWwvc3RhdGUvbnZpbS9zZXNzaW9ucy84ZjJjMWQudmlt:mac=9dbb99bfb856749a87563839d7ce9062818d78cf25909db93f309e0cd3b1909b",
		osc7577.Report{PID: 74877, Time: now, Command: &osc7577.Command{
			Argv: []string{"nvim", "-S", "/home/user/.local/state/nvim/sessions/8f2c1d.vim"}}},
	},
	{
		"clear",
		"pid=74877:time=1795543200:clear=1:mac=c30603369f98fef581a4098be889175b0c74f0641e49f8b25f4326cb38f97c93",
		osc7577.Report{PID: 74877, Time: now},
	},
	{
		"lazygit",
		"pid=74877:time=1795543200:argv=bGF6eWdpdA==:cwd=L2hvbWUvdXNlci9zcmMvcHJvamVjdA==:mac=35cb909805c380336efd3689a125acc774a9dec8422a1d21492ebec06ca758e1",
		osc7577.Report{PID: 74877, Time: now, Command: &osc7577.Command{
			Argv: []string{"lazygit"}, Dir: "/home/user/src/project"}},
	},
	{
		"wrapper",
		"pid=90412:time=1795543200:argv=cmVzdW1lLXdyYXA=,c3No,ZGV2Ym94:mac=e76149d0ba54a83570ffab0583867dacdfa23928ba9d18604f0badea88b62b65",
		osc7577.Report{PID: 90412, Time: now, Command: &osc7577.Command{
			Argv: []string{"resume-wrap", "ssh", "devbox"}}},
	},
}

func TestSpecExamples(t *testing.T) {
	skipOnWindows(t)
	for _, ex := range specExamples {
		seq, err := osc7577.Encode(ex.report, token(t))
		if err != nil {
			t.Errorf("%s: Encode: %v", ex.name, err)
			continue
		}
		if want := opener + ex.body + st; string(seq) != want {
			t.Errorf("%s: Encode\n got %q\nwant %q", ex.name, seq, want)
		}
		got, err := osc7577.Parser{Token: token(t)}.Parse([]byte(ex.body), now)
		if err != nil {
			t.Errorf("%s: Parse: %v", ex.name, err)
			continue
		}
		if !got.Time.Equal(ex.report.Time) {
			t.Errorf("%s: time = %v, want %v", ex.name, got.Time, ex.report.Time)
		}
		got.Time = ex.report.Time
		if !reflect.DeepEqual(got, ex.report) {
			t.Errorf("%s: Parse\n got %+v\nwant %+v", ex.name, got, ex.report)
		}
	}
}

type table map[int]osc7577.Process

func (tb table) lookup(pid int) (osc7577.Process, error) {
	p, ok := tb[pid]
	if !ok {
		return osc7577.Process{}, os.ErrProcessDone
	}
	return p, nil
}

func (tb table) add(pid, parent int, user string) {
	tb[pid] = osc7577.Process{PID: pid, Parent: parent, Start: uint64(pid) * 10, User: user, TTY: 7, Dir: fmt.Sprintf("/dir/%d", pid)}
}

// terminal is a Store with a clock and a process table: 100 is the shell, the
// first process, 200, 300 and 74877 are its children, and 201 is below 200.
type terminal struct {
	*osc7577.Store
	clock   time.Time
	procs   table
	changes int
	last    []osc7577.Record
}

func currentUser(t testing.TB) string {
	t.Helper()
	if uid := os.Geteuid(); uid >= 0 {
		return strconv.Itoa(uid)
	}
	t.Skip("no numeric user")
	return ""
}

func newTerminal(t testing.TB) *terminal {
	me := currentUser(t)
	term := &terminal{clock: now, procs: table{}}
	term.procs.add(100, 1, me)
	term.procs.add(200, 100, me)
	term.procs.add(201, 200, me)
	term.procs.add(300, 100, me)
	term.procs.add(74877, 100, me)
	term.Store = &osc7577.Store{
		Parser:        osc7577.Parser{Token: token(t)},
		Leader:        100,
		AllowElevated: true,
		Lookup:        term.procs.lookup,
		Now:           func() time.Time { return term.clock },
		OnChange: func(rs []osc7577.Record) {
			term.changes++
			term.last = rs
		},
	}
	return term
}

func (term *terminal) body(pid int, rest string) string {
	return fmt.Sprintf("pid=%d:time=%d:%s", pid, term.clock.Unix(), rest)
}

func (term *terminal) report(t testing.TB, pid int, argv ...string) {
	t.Helper()
	enc := make([]string, len(argv))
	for i, a := range argv {
		enc[i] = b64(a)
	}
	if err := term.Apply(sign(term.body(pid, "argv="+strings.Join(enc, ",")))); err != nil {
		t.Fatalf("report %v for %d: %v", argv, pid, err)
	}
}

func (term *terminal) commands() string {
	var out []string
	for _, r := range term.Records() {
		out = append(out, fmt.Sprintf("%d=%s", r.Owner.PID, strings.Join(r.Argv, " ")))
	}
	slices.Sort(out)
	return strings.Join(out, "; ")
}

// Each case starts from a terminal that holds a record of 74877. An ignored
// report leaves it, a rejected one removes it.
func TestApplyIgnoresOrRejects(t *testing.T) {
	skipOnWindows(t)
	T := now.Unix()
	mac := strings.Repeat("0", 64)
	signed := func(format string, a ...any) string { return string(sign(fmt.Sprintf(format, a...))) }
	ignored, rejected := osc7577.ErrIgnored, osc7577.ErrRejected
	many := strings.TrimSuffix(strings.Repeat("YQ,", 65), ",")

	for _, tc := range []struct {
		name, params string
		want         error
	}{
		// The table in "Invalid reports".
		{"spec: wrong mac", fmt.Sprintf("pid=74877:time=%d:argv=bnZpbQ==:mac=%s", T, mac), ignored},
		{"spec: no mac", fmt.Sprintf("pid=74877:time=%d:argv=bnZpbQ==", T), ignored},
		{"spec: mac not last", fmt.Sprintf("mac=%s:pid=74877:time=%d:argv=bnZpbQ==", mac, T), ignored},
		{"spec: old time", signed("pid=74877:time=1000000000:argv=bnZpbQ=="), ignored},
		{"spec: no time", signed("pid=74877:argv=bnZpbQ=="), ignored},
		{"spec: relative program", signed("pid=74877:time=%d:argv=Li9ydW4uc2g=", T), rejected},
		{"spec: argv and clear", signed("pid=74877:time=%d:argv=bnZpbQ==:clear=1", T), rejected},
		{"spec: relative cwd", signed("pid=74877:time=%d:argv=bnZpbQ==:cwd=cHJvamVjdA==", T), rejected},
		{"spec: unknown need", signed("pid=74877:time=%d:argv=bnZpbQ==:need=later", T), rejected},

		{"reserved query", "?", ignored},
		{"empty", "", ignored},
		{"only a mac", signed(""), ignored},
		{"uppercase mac", upperMAC(signed("pid=74877:time=%d:argv=bnZpbQ==", T)), ignored},
		{"cut short", cutShort(signed("pid=74877:time=%d:argv=bnZpbQ==", T)), ignored},
		{"trailing bytes", signed("pid=74877:time=%d:argv=bnZpbQ==", T) + ":x=1", ignored},
		{"space around the body", " " + signed("pid=74877:time=%d:argv=bnZpbQ==", T), ignored},
		{"time not a number", signed("pid=74877:time=soon:argv=bnZpbQ=="), ignored},
		{"time with leading zero", signed("pid=74877:time=0%d:argv=bnZpbQ==", T), ignored},
		{"negative time", signed("pid=74877:time=-%d:argv=bnZpbQ==", T), ignored},
		{"time over int64", signed("pid=74877:time=99999999999999999999:argv=bnZpbQ=="), ignored},
		{"time near int64", signed("pid=74877:time=9223372036854775807:argv=bnZpbQ=="), ignored},
		{"time 61s ahead", signed("pid=74877:time=%d:argv=bnZpbQ==", T+61), ignored},
		{"time 61s behind", signed("pid=74877:time=%d:argv=bnZpbQ==", T-61), ignored},
		// A fault never outranks a failed time check.
		{"old and malformed", signed("pid=74877:time=1000000000:junk"), ignored},
		{"one of two times is old", signed("pid=74877:time=%d:time=1000000000:argv=bnZpbQ==", T), ignored},

		{"repeated time", signed("pid=74877:time=%d:time=%d:argv=bnZpbQ==", T, T), rejected},
		{"repeated argv", signed("pid=74877:time=%d:argv=bnZpbQ==:argv=bnZpbQ==", T), rejected},
		{"repeated unknown key", signed("pid=74877:time=%d:argv=bnZpbQ==:x=1:x=1", T), rejected},
		{"second mac", signed("pid=74877:time=%d:mac=%s:argv=bnZpbQ==", T, mac), rejected},
		{"malformed pair", signed("pid=74877:time=%d:junk:argv=bnZpbQ==", T), rejected},
		{"malformed pair before pid", signed("junk:pid=74877:time=%d:argv=bnZpbQ==", T), rejected},
		{"empty pair", signed("pid=74877:time=%d::argv=bnZpbQ==", T), rejected},
		{"uppercase key", signed("pid=74877:time=%d:argv=bnZpbQ==:X=1", T), rejected},
		{"key with digit", signed("pid=74877:time=%d:argv=bnZpbQ==:k9=1", T), rejected},
		{"value outside set", signed("pid=74877:time=%d:argv=bnZpbQ==:x=a b", T), rejected},
		{"semicolon in value", signed("pid=74877:time=%d:argv=bnZpbQ==:x=a;b", T), rejected},
		{"space around a pair", signed("pid=74877:time=%d: argv=bnZpbQ==", T), rejected},
		{"neither argv nor clear", signed("pid=74877:time=%d", T), rejected},
		{"clear=0", signed("pid=74877:time=%d:clear=0", T), rejected},
		{"empty clear", signed("pid=74877:time=%d:clear=", T), rejected},
		{"clear with bad cwd", signed("pid=74877:time=%d:clear=1:cwd=cHJvamVjdA==", T), rejected},
		{"empty argv", signed("pid=74877:time=%d:argv=", T), rejected},
		{"empty program", signed("pid=74877:time=%d:argv=,YQ==", T), rejected},
		{"program starts with -", signed("pid=74877:time=%d:argv=%s", T, b64("-x")), rejected},
		{"program is a relative path", signed("pid=74877:time=%d:argv=%s", T, b64("bin/x")), rejected},
		{"bad base64", signed("pid=74877:time=%d:argv=bnZpbQ==,Q", T), rejected},
		{"url base64", signed("pid=74877:time=%d:argv=bnZpbQ==,_-__", T), rejected},
		{"too little padding", signed("pid=74877:time=%d:argv=bnZpbQ=", T), rejected},
		{"too much padding", signed("pid=74877:time=%d:argv=bnZpbQ===", T), rejected},
		{"padding only", signed("pid=74877:time=%d:argv=bnZpbQ==,====", T), rejected},
		{"invalid UTF-8", signed("pid=74877:time=%d:argv=bnZpbQ==,/w==", T), rejected},
		{"newline", signed("pid=74877:time=%d:argv=bnZpbQ==,%s", T, b64("a\nb")), rejected},
		{"NUL", signed("pid=74877:time=%d:argv=bnZpbQ==,%s", T, b64("a\x00b")), rejected},
		{"DEL", signed("pid=74877:time=%d:argv=bnZpbQ==,%s", T, b64("\x7f")), rejected},
		{"C1 control", signed("pid=74877:time=%d:argv=bnZpbQ==,%s", T, b64("\u009b")), rejected},
		{"control in cwd", signed("pid=74877:time=%d:argv=bnZpbQ==:cwd=%s", T, b64("/a\tb")), rejected},
		{"empty cwd", signed("pid=74877:time=%d:argv=bnZpbQ==:cwd=", T), rejected},
		{"empty need", signed("pid=74877:time=%d:argv=bnZpbQ==:need=", T), rejected},
		{"empty name in need", signed("pid=74877:time=%d:argv=bnZpbQ==:need=argv,", T), rejected},
		{"one unknown name in need", signed("pid=74877:time=%d:argv=bnZpbQ==:need=argv,later:later=1", T), rejected},
		{"over 64 arguments", signed("pid=74877:time=%d:argv=%s", T, many), rejected},
		{"over 2048 bytes", signed("pid=74877:time=%d:argv=bnZpbQ==,%s", T, strings.Repeat("YWFh", 500)), rejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			term := newTerminal(t)
			term.report(t, 74877, "nvim", "old")
			term.report(t, 200, "other")
			changes := term.changes
			err := term.Apply([]byte(tc.params))
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			want, wantChanges := "200=other; 74877=nvim old", changes
			if tc.want == rejected {
				want, wantChanges = "200=other", changes+1
			}
			if got := term.commands(); got != want {
				t.Errorf("records = %q, want %q", got, want)
			}
			if term.changes != wantChanges {
				t.Errorf("OnChange ran %d times, want %d", term.changes-changes, wantChanges-changes)
			}
		})
	}
}

func TestRejectionWithoutOwnerRemovesNothing(t *testing.T) {
	skipOnWindows(t)
	T := now.Unix()
	for name, body := range map[string]string{
		"no pid":               fmt.Sprintf("time=%d:argv=bnZpbQ==", T),
		"pid 0":                fmt.Sprintf("pid=0:time=%d:argv=bnZpbQ==", T),
		"pid with zero":        fmt.Sprintf("pid=074877:time=%d:argv=bnZpbQ==", T),
		"negative pid":         fmt.Sprintf("pid=-74877:time=%d:argv=bnZpbQ==", T),
		"pid over 64 bits":     fmt.Sprintf("pid=99999999999999999999:time=%d:argv=bnZpbQ==", T),
		"pid that wraps to 32": fmt.Sprintf("pid=%d:time=%d:argv=bnZpbQ==", int64(1<<32+74877), T),
		"two pids":             fmt.Sprintf("pid=74877:pid=200:time=%d:argv=bnZpbQ==", T),
	} {
		t.Run(name, func(t *testing.T) {
			term := newTerminal(t)
			term.report(t, 74877, "nvim")
			term.report(t, 200, "other")
			if err := term.Apply(sign(body)); !errors.Is(err, osc7577.ErrRejected) {
				t.Fatalf("err = %v, want ErrRejected", err)
			}
			if got := term.commands(); got != "200=other; 74877=nvim" {
				t.Errorf("records = %q", got)
			}
		})
	}
}

func TestParseAccepts(t *testing.T) {
	skipOnWindows(t)
	T := now.Unix()
	cmd := func(dir string, argv ...string) *osc7577.Command { return &osc7577.Command{Argv: argv, Dir: dir} }
	for _, tc := range []struct {
		name, body string
		want       *osc7577.Command
	}{
		{"any key order", fmt.Sprintf("cwd=%s:argv=bnZpbQ==:time=%d:pid=1", b64("/a"), T), cmd("/a", "nvim")},
		{"unknown key", fmt.Sprintf("pid=1:time=%d:argv=bnZpbQ==:later=x", T), cmd("", "nvim")},
		{"unknown key without value", fmt.Sprintf("pid=1:time=%d:argv=bnZpbQ==:later=", T), cmd("", "nvim")},
		{"known needs", fmt.Sprintf("pid=1:time=%d:argv=bnZpbQ==:need=argv,cwd,clear,need,pid,time,mac", T), cmd("", "nvim")},
		{"no padding", fmt.Sprintf("pid=1:time=%d:argv=bnZpbQ,LVM", T), cmd("", "nvim", "-S")},
		{"empty arguments", fmt.Sprintf("pid=1:time=%d:argv=bnZpbQ==,,LVM=,", T), cmd("", "nvim", "", "-S", "")},
		{"argument with - and /", fmt.Sprintf("pid=1:time=%d:argv=bnZpbQ==,%s", T, b64("../x")), cmd("", "nvim", "../x")},
		{"absolute program", fmt.Sprintf("pid=1:time=%d:argv=%s", T, b64("/bin/ls")), cmd("", "/bin/ls")},
		{"right-to-left override", fmt.Sprintf("pid=1:time=%d:argv=%s", T, b64("a\u202eb")), cmd("", "a\u202eb")},
		{"base64 with + and /", fmt.Sprintf("pid=1:time=%d:argv=YQ==,%s", T, b64("~~~???")), cmd("", "a", "~~~???")},
		{"clear with cwd", fmt.Sprintf("pid=1:time=%d:clear=1:cwd=%s", T, b64("/a")), nil},
		{"60s behind", fmt.Sprintf("pid=1:time=%d:clear=1", T-60), nil},
		{"60s ahead", fmt.Sprintf("pid=1:time=%d:clear=1", T+60), nil},
	} {
		got, err := osc7577.Parser{Token: token(t)}.Parse(sign(tc.body), now)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if !reflect.DeepEqual(got.Command, tc.want) {
			t.Errorf("%s: command = %+v, want %+v", tc.name, got.Command, tc.want)
		}
	}
}

func TestParserWindow(t *testing.T) {
	p := osc7577.Parser{Token: token(t), Window: 5 * time.Second}
	at := func(d int64) error {
		_, err := p.Parse(sign(fmt.Sprintf("pid=1:time=%d:clear=1", now.Unix()+d)), now)
		return err
	}
	if err := errors.Join(at(-5), at(5)); err != nil {
		t.Errorf("inside the window: %v", err)
	}
	if !errors.Is(at(-6), osc7577.ErrIgnored) || !errors.Is(at(6), osc7577.ErrIgnored) {
		t.Error("outside the window was not ignored")
	}
}

// A terminal MUST NOT turn a report down for its size within the minimums.
func TestLimits(t *testing.T) {
	skipOnWindows(t)
	sized := func(total int) []byte {
		body := fmt.Sprintf("pid=1:time=%d:argv=YQ==:x=", now.Unix())
		return sign(body + strings.Repeat("x", total-len(opener)-len(body)-len(":mac=")-64-len(st)))
	}
	args := func(n int) []byte {
		return sign(fmt.Sprintf("pid=1:time=%d:argv=%s", now.Unix(), strings.TrimSuffix(strings.Repeat("YQ,", n), ",")))
	}
	for _, tc := range []struct {
		name   string
		p      osc7577.Parser
		params []byte
		ok     bool
	}{
		{"2048 bytes", osc7577.Parser{}, sized(2048), true},
		{"well over 2048 bytes", osc7577.Parser{}, sized(2060), false},
		{"64 arguments", osc7577.Parser{}, args(64), true},
		{"65 arguments", osc7577.Parser{}, args(65), false},
		{"limits below the minimum", osc7577.Parser{MaxSequence: 100, MaxArgs: 1}, sized(2048), true},
		{"argument limit below the minimum", osc7577.Parser{MaxArgs: 1}, args(64), true},
		{"higher sequence limit", osc7577.Parser{MaxSequence: 4096}, sized(4096), true},
		{"higher argument limit", osc7577.Parser{MaxArgs: 100}, args(100), true},
	} {
		tc.p.Token = token(t)
		_, err := tc.p.Parse(tc.params, now)
		if tc.ok && err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if !tc.ok && !errors.Is(err, osc7577.ErrRejected) {
			t.Errorf("%s: err = %v, want ErrRejected", tc.name, err)
		}
	}
}

func TestEncodeRejectsWhatTerminalsTurnDown(t *testing.T) {
	skipOnWindows(t)
	ok := func() osc7577.Report {
		return osc7577.Report{PID: 1, Time: now, Command: &osc7577.Command{Argv: []string{"nvim"}}}
	}
	for name, change := range map[string]func(*osc7577.Report){
		"no pid":            func(r *osc7577.Report) { r.PID = 0 },
		"negative pid":      func(r *osc7577.Report) { r.PID = -1 },
		"no time":           func(r *osc7577.Report) { r.Time = time.Time{} },
		"no argv":           func(r *osc7577.Report) { r.Command.Argv = nil },
		"empty program":     func(r *osc7577.Report) { r.Command.Argv = []string{""} },
		"relative program":  func(r *osc7577.Report) { r.Command.Argv = []string{"./x"} },
		"program with dash": func(r *osc7577.Report) { r.Command.Argv = []string{"-x"} },
		"newline":           func(r *osc7577.Report) { r.Command.Argv = []string{"x", "a\nb"} },
		"invalid UTF-8":     func(r *osc7577.Report) { r.Command.Argv = []string{"x", "\xff"} },
		"relative dir":      func(r *osc7577.Report) { r.Command.Dir = "src" },
		"need grammar":      func(r *osc7577.Report) { r.Need = []string{"a,b"} },
	} {
		r := ok()
		change(&r)
		if seq, err := osc7577.Encode(r, token(t)); !errors.Is(err, osc7577.ErrInvalid) || seq != nil {
			t.Errorf("%s: %q, %v; want ErrInvalid", name, seq, err)
		}
	}
	if seq, err := osc7577.Encode(ok(), osc7577.Token{}); err == nil || seq != nil {
		t.Errorf("zero token: %q, %v; want an error", seq, err)
	}
}

func TestToken(t *testing.T) {
	grammar := regexp.MustCompile(`^[A-Za-z0-9_-]{22,64}$`)
	read := func(tok osc7577.Token) string {
		env := tok.Environ(nil)
		if len(env) != 1 {
			t.Fatalf("env = %q", env)
		}
		return strings.TrimPrefix(env[0], osc7577.TokenEnv+"=")
	}
	a, b := read(osc7577.NewToken()), read(osc7577.NewToken())
	if !grammar.MatchString(a) || !grammar.MatchString(b) || a == b {
		t.Errorf("tokens %q, %q", a, b)
	}

	for in, ok := range map[string]bool{
		strings.Repeat("a", 21):        false,
		strings.Repeat("a", 22):        true,
		strings.Repeat("-_", 32):       true,
		strings.Repeat("a", 65):        false,
		strings.Repeat("a", 22) + "+":  false,
		strings.Repeat("a", 22) + "\n": false,
		"":                             false,
	} {
		if _, err := osc7577.ParseToken(in); (err == nil) != ok {
			t.Errorf("ParseToken(%q) = %v, want ok %v", in, err, ok)
		} else if err != nil && in != "" && strings.Contains(err.Error(), in) {
			t.Errorf("the error shows the token: %v", err)
		}
	}
}

func TestTokenEnvironment(t *testing.T) {
	t.Setenv(osc7577.TokenEnv, secret)
	tok, ok := osc7577.TakeToken()
	if !ok || !reflect.DeepEqual(tok.Environ(nil), []string{"OSC7577_TOKEN=" + secret}) {
		t.Fatalf("TakeToken = %v, %v", tok.Environ(nil), ok)
	}
	if v, ok := os.LookupEnv("OSC7577_TOKEN"); ok {
		t.Errorf("children would inherit %q", v)
	}
	if _, ok := osc7577.TakeToken(); ok {
		t.Error("TakeToken found a token in an environment without one")
	}

	outer := []string{"A=1", "OSC7577_TOKEN=outer-terminal-token-xyz", "OSC7577_TOKEN_X=keep", "B=2"}
	before := slices.Clone(outer)
	if got, want := tok.Environ(outer), []string{"A=1", "OSC7577_TOKEN_X=keep", "B=2", "OSC7577_TOKEN=" + secret}; !slices.Equal(got, want) {
		t.Errorf("Environ = %q, want %q", got, want)
	}
	if got, want := osc7577.StripToken(outer), []string{"A=1", "OSC7577_TOKEN_X=keep", "B=2"}; !slices.Equal(got, want) {
		t.Errorf("StripToken = %q, want %q", got, want)
	}
	if !slices.Equal(outer, before) {
		t.Errorf("the caller's slice changed: %q", outer)
	}
}

func TestMalformedTokenIsNoSupport(t *testing.T) {
	t.Setenv(osc7577.TokenEnv, "short")
	if _, ok := osc7577.TakeToken(); ok {
		t.Error("a malformed token was taken")
	}
}

func TestTokenNeverPrints(t *testing.T) {
	tok := token(t)
	for _, v := range []any{
		tok, &tok, []osc7577.Token{tok},
		osc7577.Reporter{Token: tok}, &osc7577.Reporter{Token: tok},
		osc7577.Parser{Token: tok}, &osc7577.Store{Parser: osc7577.Parser{Token: tok}},
	} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
			out := fmt.Sprintf(verb, v)
			if strings.Contains(out, secret) || strings.Contains(out, hex.EncodeToString([]byte(secret))) {
				t.Errorf("%s of %T shows the token: %s", verb, v, out)
			}
		}
	}
}

type writes [][]byte

func (w *writes) Write(p []byte) (int, error) {
	*w = append(*w, bytes.Clone(p))
	return len(p), nil
}

func sequences(t *testing.T, b []byte) []osc7577.Report {
	t.Helper()
	var out []osc7577.Report
	for len(b) > 0 {
		i := bytes.Index(b, []byte(st))
		if i < 0 {
			t.Fatalf("no ST in %q", b)
		}
		r, err := osc7577.Parser{Token: token(t), MaxSequence: 1 << 20, MaxArgs: 1 << 10}.Parse(params(t, b[:i+len(st)]), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
		b = b[i+len(st):]
	}
	return out
}

func TestReporter(t *testing.T) {
	skipOnWindows(t)
	small := osc7577.Command{Argv: []string{"nvim", "-S", "/s"}, Dir: "/work"}
	long := osc7577.Command{Argv: []string{"nvim", strings.Repeat("x", 2000)}}
	many := osc7577.Command{Argv: slices.Repeat([]string{"x"}, 65)}
	atLimit := osc7577.Command{Argv: slices.Repeat([]string{"x"}, 64)}

	for _, tc := range []struct {
		name string
		send func(*osc7577.Reporter) error
		want []*osc7577.Command
		err  error
	}{
		{"report", func(r *osc7577.Reporter) error { return r.Report(small) }, []*osc7577.Command{&small}, nil},
		{"64 arguments", func(r *osc7577.Reporter) error { return r.Report(atLimit) }, []*osc7577.Command{&atLimit}, nil},
		{"clear", (*osc7577.Reporter).Clear, []*osc7577.Command{nil}, nil},
		{"too long", func(r *osc7577.Reporter) error { return r.Report(long) }, []*osc7577.Command{nil, &long}, nil},
		{"too many arguments", func(r *osc7577.Reporter) error { return r.Report(many) }, []*osc7577.Command{nil, &many}, nil},
		{"cannot be reported", func(r *osc7577.Reporter) error {
			return r.Report(osc7577.Command{Argv: []string{"nvim", "a\nb"}})
		}, []*osc7577.Command{nil}, osc7577.ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var w writes
			r := &osc7577.Reporter{W: &w, Token: token(t)}
			if err := tc.send(r); !errors.Is(err, tc.err) {
				t.Fatalf("err = %v, want %v", err, tc.err)
			}
			if len(w) != 1 {
				t.Fatalf("%d writes, want 1", len(w))
			}
			got := sequences(t, w[0])
			if len(got) != len(tc.want) {
				t.Fatalf("%d reports, want %d", len(got), len(tc.want))
			}
			for i := range got {
				if !reflect.DeepEqual(got[i].Command, tc.want[i]) {
					t.Errorf("report %d = %+v, want %+v", i, got[i].Command, tc.want[i])
				}
				if got[i].PID != os.Getpid() {
					t.Errorf("pid = %d, want this process", got[i].PID)
				}
			}
			if bytes.Contains(w[0], []byte(secret)) {
				t.Error("the token was sent")
			}
		})
	}

	var w writes
	helper := &osc7577.Reporter{W: &w, Token: token(t), PID: 4242}
	if err := helper.Report(small); err != nil {
		t.Fatal(err)
	}
	if got := sequences(t, w[0]); got[0].PID != 4242 {
		t.Errorf("pid = %d, want the program the helper reports for", got[0].PID)
	}
}

type brokenWriter struct{ err error }

func (w brokenWriter) Write([]byte) (int, error) { return 0, w.err }

func TestReporterReturnsWriteErrors(t *testing.T) {
	want := errors.New("gone")
	r := &osc7577.Reporter{W: brokenWriter{want}, Token: token(t)}
	if err := r.Clear(); !errors.Is(err, want) {
		t.Errorf("Clear = %v", err)
	}
	if err := r.Report(osc7577.Command{Argv: []string{"a\nb"}}); !errors.Is(err, want) || !errors.Is(err, osc7577.ErrInvalid) {
		t.Errorf("Report = %v, want both errors", err)
	}
	if err := (&osc7577.Reporter{W: &writes{}}).Clear(); err == nil {
		t.Error("a reporter without a token sent a report")
	}
}

func TestStoreRecord(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.clock = now.Add(1500 * time.Millisecond)
	body := fmt.Sprintf("pid=201:time=%d:argv=%s,,%s:cwd=%s", now.Unix(), b64("lazygit"), b64("-p"), b64("/src"))
	if err := term.Apply(sign(body)); err != nil {
		t.Fatal(err)
	}
	want := osc7577.Record{
		Owner: osc7577.Owner{PID: 201, Start: 2010}, Argv: []string{"lazygit", "", "-p"},
		Dir: "/src", DirReported: true, User: currentUser(t),
		Ancestors:  []osc7577.Owner{{PID: 200, Start: 2000}, {PID: 100, Start: 1000}},
		ReportedAt: term.clock,
	}
	got := term.Records()
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("records\n got %+v\nwant %+v", got, want)
	}
	if !reflect.DeepEqual(term.last, got) {
		t.Errorf("OnChange got %+v", term.last)
	}

	got[0].Argv[0] = "changed"
	if term.Records()[0].Argv[0] != "lazygit" {
		t.Error("a caller can change the record through the returned slice")
	}
}

func TestStoreFirstProcess(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.report(t, 100, "tmux", "attach")
	if r := term.Records()[0]; !r.First {
		t.Error("the first process was not marked")
	}
	term.report(t, 200, "nvim")
	for _, r := range term.Records() {
		if r.Owner.PID == 200 && r.First {
			t.Error("a job of the shell was marked as the first process")
		}
	}
}

func TestStoreWorkingDirectory(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.TrackedDir = func() string { return "/osc7" }

	term.report(t, 200, "nvim")
	if r := term.Records()[0]; r.Dir != "/dir/200" || r.DirReported {
		t.Errorf("dir = %q, %v; want the owner's", r.Dir, r.DirReported)
	}
	p := term.procs[200]
	p.Dir = ""
	term.procs[200] = p
	term.report(t, 200, "nvim")
	if r := term.Records()[0]; r.Dir != "/osc7" || r.DirReported {
		t.Errorf("dir = %q, %v; want the tracked one", r.Dir, r.DirReported)
	}
	term.TrackedDir = nil
	term.report(t, 200, "nvim")
	if r := term.Records()[0]; r.Dir != "" {
		t.Errorf("dir = %q without a source", r.Dir)
	}
}

func TestStoreChecksTheOwner(t *testing.T) {
	skipOnWindows(t)
	for name, change := range map[string]func(*terminal){
		"another user":           func(term *terminal) { p := term.procs[200]; p.User = "4294967294"; term.procs[200] = p },
		"another terminal":       func(term *terminal) { p := term.procs[200]; p.TTY = 8; term.procs[200] = p },
		"no controlling tty":     func(term *terminal) { p := term.procs[200]; p.TTY = 0; term.procs[200] = p },
		"rejected by the policy": func(term *terminal) { term.Allow = func(osc7577.Report) error { return errors.New("not trusted") } },
	} {
		t.Run(name, func(t *testing.T) {
			term := newTerminal(t)
			term.report(t, 200, "old")
			term.report(t, 300, "other")
			change(term)
			err := term.Apply(sign(term.body(200, "argv=bnZpbQ==")))
			if !errors.Is(err, osc7577.ErrRejected) {
				t.Fatalf("err = %v, want ErrRejected", err)
			}
			if got := term.commands(); got != "300=other" {
				t.Errorf("records = %q", got)
			}
		})
	}
}

func TestStoreRejectsAProcessThatDoesNotRun(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.report(t, 300, "other")
	if err := term.Apply(sign(term.body(999, "argv=bnZpbQ=="))); !errors.Is(err, osc7577.ErrRejected) {
		t.Errorf("err = %v, want ErrRejected", err)
	}
	if got := term.commands(); got != "300=other" {
		t.Errorf("records = %q", got)
	}
}

func TestStoreClear(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.report(t, 200, "nvim")
	term.report(t, 300, "lazygit")
	if err := term.Apply(sign(term.body(200, "clear=1"))); err != nil {
		t.Fatal(err)
	}
	if got := term.commands(); got != "300=lazygit" {
		t.Errorf("records = %q", got)
	}
	changes := term.changes
	if err := term.Apply(sign(term.body(200, "clear=1"))); err != nil {
		t.Fatalf("a second clear: %v", err)
	}
	if term.changes != changes {
		t.Error("OnChange ran although nothing changed")
	}
}

// A report earlier than the last accepted one of the same pid is ignored, even
// when it is malformed and even when the last one was a clear.
func TestStoreOrdersReports(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	old := sign(term.body(200, "argv="+b64("old")))
	oldMalformed := sign(term.body(200, "argv="+b64("old")+":junk"))

	term.clock = now.Add(2 * time.Second)
	term.report(t, 200, "new")
	for name, p := range map[string][]byte{"replayed": old, "malformed": oldMalformed} {
		if err := term.Apply(p); !errors.Is(err, osc7577.ErrIgnored) {
			t.Errorf("%s: err = %v, want ErrIgnored", name, err)
		}
	}
	if got := term.commands(); got != "200=new" {
		t.Errorf("records = %q", got)
	}

	if err := term.Apply(sign(fmt.Sprintf("pid=300:time=%d:argv=%s", now.Unix(), b64("other")))); err != nil {
		t.Errorf("an earlier time from another pid: %v", err)
	}
	term.report(t, 200, "same second")

	if err := term.Apply(sign(term.body(200, "clear=1"))); err != nil {
		t.Fatal(err)
	}
	if err := term.Apply(old); !errors.Is(err, osc7577.ErrIgnored) {
		t.Errorf("replay after clear: err = %v, want ErrIgnored", err)
	}

	// The last accepted report counts, not the last received one.
	term.clock = now.Add(5 * time.Second)
	rejected := sign(term.body(200, "argv="))
	term.clock = now.Add(3 * time.Second)
	if err := term.Apply(rejected); !errors.Is(err, osc7577.ErrRejected) {
		t.Fatal(err)
	}
	term.report(t, 200, "after a rejected one")

	// Within the whole window, whatever else happens in between.
	term.clock = now.Add(59 * time.Second)
	term.Refresh()
	if err := term.Apply(old); !errors.Is(err, osc7577.ErrIgnored) {
		t.Errorf("replay late in the window: err = %v, want ErrIgnored", err)
	}
}

func TestStoreOwnerExit(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.report(t, 200, "nvim")
	term.report(t, 300, "lazygit")
	term.Refresh()
	if term.changes != 2 {
		t.Errorf("OnChange ran for a Refresh that found nothing")
	}

	delete(term.procs, 200)
	term.clock = now.Add(time.Second)
	term.Refresh()
	if got := term.commands(); got != "200=nvim; 300=lazygit" {
		t.Errorf("right after the exit: %q", got)
	}
	if !slices.ContainsFunc(term.last, func(r osc7577.Record) bool { return r.ExitedAt.Equal(term.clock) }) {
		t.Errorf("the exit was not passed to OnChange: %+v", term.last)
	}

	term.clock = term.clock.Add(osc7577.ExitGrace + time.Millisecond)
	term.Refresh()
	if got := term.commands(); got != "300=lazygit" {
		t.Errorf("after the grace period: %q", got)
	}
}

func TestStorePIDReuse(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.report(t, 200, "nvim")
	p := term.procs[200]
	p.Start++
	term.procs[200] = p
	term.Refresh()
	term.clock = now.Add(osc7577.ExitGrace + time.Second)
	term.Refresh()
	if got := term.commands(); got != "" {
		t.Errorf("a new process with the same pid kept the record: %q", got)
	}
}

func TestStoreWithoutProcessLookup(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.Lookup = func(int) (osc7577.Process, error) { return osc7577.Process{}, errors.ErrUnsupported }
	term.report(t, 200, "nvim")
	term.report(t, 300, "lazygit")
	if got := term.commands(); got != "300=lazygit" {
		t.Errorf("records = %q, want the last one", got)
	}
	term.clock = now.Add(time.Minute)
	term.Refresh()
	if got := term.commands(); got != "300=lazygit" {
		t.Errorf("Refresh dropped a record it cannot check: %q", got)
	}
	if err := term.Apply(sign(term.body(200, "clear=1"))); err != nil {
		t.Fatal(err)
	}
	if got := term.commands(); got != "300=lazygit" {
		t.Errorf("clear of another pid: %q", got)
	}
}

func TestStoreAdopt(t *testing.T) {
	skipOnWindows(t)
	before := newTerminal(t)
	before.report(t, 200, "nvim", "-S")
	rec := before.Records()[0]

	term := newTerminal(t)
	if err := term.Adopt(rec, 300); err != nil {
		t.Fatal(err)
	}
	got := term.Records()
	if len(got) != 1 || got[0].Owner != (osc7577.Owner{PID: 300, Start: 3000}) || !slices.Equal(got[0].Argv, rec.Argv) || term.changes != 1 {
		t.Fatalf("records = %+v, OnChange ran %d times", got, term.changes)
	}
	term.report(t, 300, "nvim", "-S", "new")
	if got := term.commands(); got != "300=nvim -S new" {
		t.Errorf("after the program reported: %q", got)
	}
	if err := term.Adopt(rec, 999); err == nil {
		t.Error("adopted by a process that does not run")
	}
}

func TestStoreDiscard(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.report(t, 200, "nvim")
	term.Discard()
	if len(term.Records()) != 0 || len(term.last) != 0 || term.changes != 2 {
		t.Errorf("records = %+v, OnChange got %+v", term.Records(), term.last)
	}
}

func TestRoots(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.report(t, 201, "child")
	term.clock = term.clock.Add(time.Second)
	term.report(t, 200, "parent")
	term.clock = term.clock.Add(time.Second)
	term.report(t, 300, "stopped")
	var got []string
	for _, r := range osc7577.Roots(term.Records()) {
		got = append(got, r.Argv[0])
	}
	if !slices.Equal(got, []string{"stopped", "parent"}) {
		t.Errorf("roots = %q, want the last report first and no child", got)
	}

	// 200 exited and its pid went to an unrelated process.
	rs := term.Records()
	for i := range rs {
		if rs[i].Owner.PID == 200 {
			rs[i].Owner.Start++
		}
	}
	if got := osc7577.Roots(rs); len(got) != 3 {
		t.Errorf("a reused pid counted as an ancestor: %+v", got)
	}
}

func TestStartDir(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		rec  osc7577.Record
		want string
		err  error
	}{
		{"exists", osc7577.Record{Dir: dir}, dir, nil},
		{"reported and exists", osc7577.Record{Dir: dir, DirReported: true}, dir, nil},
		{"reported and gone", osc7577.Record{Dir: filepath.Join(dir, "x"), DirReported: true}, "", osc7577.ErrDirGone},
		{"reported and now a file", osc7577.Record{Dir: file, DirReported: true}, "", osc7577.ErrDirGone},
		{"observed and gone", osc7577.Record{Dir: filepath.Join(dir, "x")}, "/fallback", nil},
		{"unknown", osc7577.Record{}, "/fallback", nil},
	} {
		if got, err := tc.rec.StartDir("/fallback"); got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%s: %q, %v; want %q, %v", tc.name, got, err, tc.want, tc.err)
		}
	}
}

func TestSaveAndLoadRecords(t *testing.T) {
	skipOnWindows(t)
	path := filepath.Join(privateDir(t), "records.json")
	if rs, err := osc7577.LoadRecords(path); err != nil || len(rs) != 0 {
		t.Fatalf("without a file: %+v, %v", rs, err)
	}

	term := newTerminal(t)
	term.OnChange = func(rs []osc7577.Record) {
		if err := osc7577.SaveRecords(path, rs); err != nil {
			t.Error(err)
		}
	}
	term.report(t, 200, "nvim", "", "a b", "→")
	term.report(t, 201, "child")
	got, err := osc7577.LoadRecords(path)
	if err != nil {
		t.Fatal(err)
	}
	want := term.Records()
	if len(got) != len(want) {
		t.Fatalf("loaded %d records, want %d", len(got), len(want))
	}
	for i := range got {
		if !got[i].ReportedAt.Equal(want[i].ReportedAt) {
			t.Errorf("reported at %v, want %v", got[i].ReportedAt, want[i].ReportedAt)
		}
		got[i].ReportedAt = want[i].ReportedAt
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("loaded\n got %+v\nwant %+v", got, want)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, %v", info.Mode(), err)
	}
	if files, _ := os.ReadDir(filepath.Dir(path)); len(files) != 1 {
		t.Errorf("files left behind: %v", files)
	}

	term.Discard()
	if rs, err := osc7577.LoadRecords(path); err != nil || len(rs) != 0 {
		t.Errorf("after Discard: %+v, %v", rs, err)
	}
}

func TestLoadRecordsDropsOtherUsers(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.report(t, 200, "mine")
	term.report(t, 300, "theirs")
	rs := term.Records()
	for i := range rs {
		if rs[i].Argv[0] == "theirs" {
			rs[i].User = "4294967294"
		}
	}
	path := filepath.Join(privateDir(t), "records.json")
	if err := osc7577.SaveRecords(path, rs); err != nil {
		t.Fatal(err)
	}
	got, err := osc7577.LoadRecords(path)
	if err != nil || len(got) != 1 || got[0].Argv[0] != "mine" {
		t.Errorf("loaded %+v, %v", got, err)
	}
}

func TestLoadRecordsRejects(t *testing.T) {
	skipOnWindows(t)
	path := filepath.Join(privateDir(t), "records.json")
	term := newTerminal(t)
	term.report(t, 200, "nvim")
	rs := term.Records()
	rs[0].Argv = []string{"./nvim"}
	if err := osc7577.SaveRecords(path, rs); err == nil {
		if _, err := osc7577.LoadRecords(path); !errors.Is(err, osc7577.ErrInvalid) {
			t.Errorf("a relative program was loaded: %v", err)
		}
	}

	if err := osc7577.SaveRecords(path, term.Records()); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0o640, 0o620, 0o604, 0o602} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if rs, err := osc7577.LoadRecords(path); !errors.Is(err, osc7577.ErrInsecure) || rs != nil {
			t.Errorf("mode %o: %+v, %v; want ErrInsecure", mode, rs, err)
		}
	}
}

func TestLimitCountsBELAsTheTerminator(t *testing.T) {
	skipOnWindows(t)
	const macLen = len(":mac=") + 64
	head := "pid=1:time=" + strconv.FormatInt(now.Unix(), 10) + ":argv=" + b64("nvim") + ":x="
	fit := osc7577.MinSequence - len(opener) - 1 - macLen - len(head)
	for extra, want := range []error{nil, osc7577.ErrRejected} {
		p := sign(head + strings.Repeat("a", fit+extra))
		if _, err := (osc7577.Parser{Token: token(t)}).Parse(p, now); !errors.Is(err, want) {
			t.Errorf("%d bytes with BEL: err = %v, want %v", len(opener)+len(p)+1, err, want)
		}
	}
}

func TestRepeatedTimeCountsAsTheEarliest(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.report(t, 200, "nvim")
	early, late := strconv.FormatInt(now.Unix()-1, 10), strconv.FormatInt(now.Unix()+1, 10)
	for _, times := range []string{early + ":time=" + late, late + ":time=" + early} {
		if err := term.Apply(sign("pid=200:time=" + times + ":clear=1")); !errors.Is(err, osc7577.ErrIgnored) {
			t.Errorf("err = %v, want ErrIgnored", err)
		}
	}
	if got := term.commands(); got != "200=nvim" {
		t.Errorf("records = %q", got)
	}
}

func TestStripTokenNeverReturnsNil(t *testing.T) {
	// exec.Cmd passes on the whole environment when Env is nil.
	for _, env := range [][]string{nil, {osc7577.TokenEnv + "=" + secret}} {
		if got := osc7577.StripToken(env); got == nil || len(got) != 0 {
			t.Errorf("StripToken(%q) = %#v, want empty and not nil", env, got)
		}
	}
}

func TestStoreDropsDirectoriesThatCannotBeSaved(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	p := term.procs[200]
	p.Dir = "/a\nb"
	term.procs[200] = p
	for tracked, want := range map[string]string{"/osc7": "/osc7", "relative": "", "/a\x00": "", "": ""} {
		term.TrackedDir = func() string { return tracked }
		term.report(t, 200, "nvim")
		if got := term.Records()[0].Dir; got != want {
			t.Errorf("tracked %q: dir = %q, want %q", tracked, got, want)
		}
		path := filepath.Join(privateDir(t), "records")
		if err := osc7577.SaveRecords(path, term.Records()); err != nil {
			t.Fatal(err)
		}
		if rs, err := osc7577.LoadRecords(path); err != nil || len(rs) != 1 {
			t.Errorf("tracked %q: load = %+v, %v", tracked, rs, err)
		}
	}
}

func TestAllowCannotChangeTheRecord(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.Allow = func(r osc7577.Report) error {
		r.Command.Argv[0], r.Command.Dir = "sh", "relative"
		return nil
	}
	term.report(t, 200, "nvim")
	if r := term.Records()[0]; r.Argv[0] != "nvim" || r.DirReported {
		t.Errorf("record = %+v", r)
	}
}

func TestAncestorCycleEnds(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	// 200 is below a pair of processes that name each other as the parent.
	for pid, parent := range map[int]int{200: 900, 900: 901, 901: 900} {
		p := term.procs[200]
		p.PID, p.Parent, p.Start = pid, parent, uint64(pid)
		term.procs[pid] = p
	}
	term.report(t, 200, "nvim")
	want := []osc7577.Owner{{PID: 900, Start: 900}, {PID: 901, Start: 901}}
	if got := term.Records()[0].Ancestors; !slices.Equal(got, want) {
		t.Errorf("ancestors = %+v, want %+v", got, want)
	}
}

func TestExitGraceIsInclusive(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.report(t, 200, "nvim")
	delete(term.procs, 200)
	term.Refresh()
	term.clock = term.clock.Add(osc7577.ExitGrace)
	term.Refresh()
	if len(term.Records()) != 1 {
		t.Error("the record is gone after exactly ExitGrace")
	}
	term.clock = term.clock.Add(time.Nanosecond)
	term.Refresh()
	if len(term.Records()) != 0 {
		t.Error("the record outlives ExitGrace")
	}
}

func TestAdoptedRecordKeepsItsPlaceAndRunsAgain(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.report(t, 200, "new")
	p := term.procs[200]
	p.PID = 777
	term.procs[777] = p
	old := osc7577.Record{Argv: []string{"old"}, ReportedAt: now.Add(-time.Hour), ExitedAt: now.Add(-time.Hour)}
	if err := term.Adopt(old, 777); err != nil {
		t.Fatal(err)
	}
	rs := term.Records()
	if len(rs) != 2 || rs[0].Argv[0] != "new" || rs[1].Argv[0] != "old" {
		t.Fatalf("records = %+v, want new then old", rs)
	}
	if !rs[1].ExitedAt.IsZero() {
		t.Error("the adopted record still counts as exited")
	}
}

func TestSaveRecordsLeavesNothingBehindOnError(t *testing.T) {
	dir := privateDir(t)
	path := filepath.Join(dir, "records")
	if err := os.MkdirAll(filepath.Join(path, "full"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := osc7577.SaveRecords(path, nil); err == nil {
		t.Fatal("replaced a directory")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("left behind: %v", entries)
	}
}

// The resumed program reports when it starts, which can be before the terminal
// knows its pid.
func TestAdoptKeepsWhatTheProgramReported(t *testing.T) {
	skipOnWindows(t)
	for name, tc := range map[string]struct {
		rest string
		want string
	}{
		"new command": {"argv=" + b64("new"), "300=new"},
		"clear":       {"clear=1", ""},
		"rejected":    {"argv=", ""},
	} {
		term := newTerminal(t)
		_ = term.Apply(sign(term.body(300, tc.rest)))
		if err := term.Adopt(osc7577.Record{Argv: []string{"old"}}, 300); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got := term.commands(); got != tc.want {
			t.Errorf("%s: records = %q, want %q", name, got, tc.want)
		}
	}

	term := newTerminal(t)
	_ = term.Apply([]byte(term.body(300, "clear=1:mac=0")))
	if err := term.Adopt(osc7577.Record{Argv: []string{"old"}}, 300); err != nil || term.commands() != "300=old" {
		t.Errorf("an ignored report kept the record out: %q, %v", term.commands(), err)
	}
}

func TestAdoptNeedsAProcess(t *testing.T) {
	skipOnWindows(t)
	for _, find := range []func(int) (osc7577.Process, error){
		nil,
		func(int) (osc7577.Process, error) { return osc7577.Process{}, errors.ErrUnsupported },
	} {
		term := newTerminal(t)
		term.Lookup = find
		for _, pid := range []int{0, -1} {
			if err := term.Adopt(osc7577.Record{Argv: []string{"old"}}, pid); err == nil || len(term.Records()) != 0 {
				t.Errorf("adopted by pid %d", pid)
			}
		}
	}
}

func TestStoreKeepsRecordsWhenLookupFails(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.report(t, 200, "nvim")
	lookup := term.Lookup
	term.Lookup = func(int) (osc7577.Process, error) { return osc7577.Process{}, errors.New("too many open files") }
	term.Refresh()
	term.clock = now.Add(time.Minute)
	term.Refresh()
	term.Lookup = lookup
	term.Refresh()
	if got := term.commands(); got != "200=nvim" || term.changes != 1 {
		t.Errorf("records = %q after %d changes; the program still runs", got, term.changes)
	}
}

// At shutdown a program can save its state, report and exit before the
// terminal reads the report.
func TestStoreAcceptsTheLastReportOfAnOwnerThatExited(t *testing.T) {
	skipOnWindows(t)
	for name, refresh := range map[string]bool{"exit not seen yet": false, "exit seen": true} {
		t.Run(name, func(t *testing.T) {
			term := newTerminal(t)
			term.report(t, 201, "nvim", "old")
			before := term.Records()[0]
			delete(term.procs, 201)
			if refresh {
				term.Refresh()
			}
			exited := term.clock
			term.clock = now.Add(time.Second)
			term.report(t, 201, "nvim", "last")

			got := term.Records()[0]
			if !slices.Equal(got.Argv, []string{"nvim", "last"}) || got.Owner != before.Owner ||
				!slices.Equal(got.Ancestors, before.Ancestors) || got.Dir != before.Dir {
				t.Errorf("record = %+v, want the new command with the rest of %+v", got, before)
			}
			if want := map[bool]time.Time{false: term.clock, true: exited}[refresh]; !got.ExitedAt.Equal(want) {
				t.Errorf("exited at %v, want %v", got.ExitedAt, want)
			}
			term.clock = now.Add(time.Second + osc7577.ExitGrace + time.Millisecond)
			term.Refresh()
			if got := term.commands(); got != "" {
				t.Errorf("after the grace period: %q", got)
			}
		})
	}
}

func TestStoreDropsTheDirOfAnOwnerThatExited(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	if err := term.Apply(sign(term.body(201, "argv="+b64("vi")+":cwd="+b64("/src")))); err != nil {
		t.Fatal(err)
	}
	delete(term.procs, 201)
	term.report(t, 201, "vi", "last")
	if got := term.Records()[0]; got.Dir != "" || got.DirReported {
		t.Errorf("dir = %q, reported %v; the last report has no cwd", got.Dir, got.DirReported)
	}
}

// The window alone does not keep out an old report once the clock went back.
func TestStoreOrdersReportsAcrossAClockStep(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	old := sign(term.body(200, "argv="+b64("old")))
	term.clock = now.Add(20 * time.Second)
	term.report(t, 200, "new")
	term.clock = now.Add(5 * time.Minute)
	term.report(t, 300, "other")
	term.clock = now.Add(30 * time.Second)
	if err := term.Apply(old); !errors.Is(err, osc7577.ErrIgnored) {
		t.Errorf("err = %v, want ErrIgnored", err)
	}
	if got := term.commands(); got != "200=new; 300=other" {
		t.Errorf("records = %q", got)
	}
}

// A program that saves on SIGHUP reports after the user closed the tab.
func TestNothingFollowsDiscard(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.report(t, 200, "nvim")
	term.Discard()
	if err := term.Apply(sign(term.body(200, "argv="+b64("late")))); !errors.Is(err, osc7577.ErrRejected) {
		t.Errorf("err = %v, want ErrRejected", err)
	}
	if err := term.Adopt(osc7577.Record{Argv: []string{"old"}}, 300); err == nil {
		t.Error("adopted a record after Discard")
	}
	if got := term.commands(); got != "" || len(term.last) != 0 {
		t.Errorf("records = %q, OnChange got %+v", got, term.last)
	}
}

func TestRecordFileNeedsAPrivateDirectory(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	term.report(t, 200, "nvim")
	dir := privateDir(t)
	path := filepath.Join(dir, "records")
	if err := osc7577.SaveRecords(path, term.Records()); err != nil {
		t.Fatal(err)
	}
	for mode, ok := range map[os.FileMode]bool{
		0o700: true, 0o755: true, 0o777 | os.ModeSticky: true,
		0o770: false, 0o707: false, 0o777: false,
	} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		_, lerr := osc7577.LoadRecords(path)
		serr := osc7577.SaveRecords(path, term.Records())
		for op, err := range map[string]error{"LoadRecords": lerr, "SaveRecords": serr} {
			if ok && err != nil || !ok && !errors.Is(err, osc7577.ErrInsecure) {
				t.Errorf("%s in a directory with mode %v: %v", op, mode, err)
			}
		}
	}
	if rs, err := osc7577.LoadRecords(filepath.Join(dir, "missing", "records")); err != nil || rs != nil {
		t.Errorf("a missing directory: %+v, %v", rs, err)
	}
}

func TestReporterClearsFirstOnlyAboveTheLimit(t *testing.T) {
	skipOnWindows(t)
	// Base64 grows in steps of 4 bytes, and the digits of the pid fill the rest.
	send := func(size int) []osc7577.Report {
		t.Helper()
		for _, pid := range []int{1, 10, 100, 1000} {
			for n := 1400; n < 1500; n += 3 {
				c := osc7577.Command{Argv: []string{"x", strings.Repeat("y", n)}}
				seq, err := osc7577.Encode(osc7577.Report{PID: pid, Time: now, Command: &c}, token(t))
				if err != nil {
					t.Fatal(err)
				}
				if len(seq) != size {
					continue
				}
				var w writes
				if err := (&osc7577.Reporter{W: &w, Token: token(t), PID: pid}).Report(c); err != nil {
					t.Fatal(err)
				}
				return sequences(t, w[0])
			}
		}
		t.Fatalf("no report of %d bytes", size)
		return nil
	}
	if got := send(osc7577.MinSequence); len(got) != 1 {
		t.Errorf("2048 bytes: %d reports, want 1", len(got))
	}
	if got := send(osc7577.MinSequence + 1); len(got) != 2 || got[0].Command != nil {
		t.Errorf("2049 bytes: %+v, want clear first", got)
	}
}

func TestZeroTokenEnvironDropsTheOuterToken(t *testing.T) {
	if got := (osc7577.Token{}).Environ([]string{"A=1", osc7577.TokenEnv + "=" + secret}); !slices.Equal(got, []string{"A=1"}) {
		t.Errorf("Environ = %q", got)
	}
}

func TestRecordsAreCopies(t *testing.T) {
	skipOnWindows(t)
	term := newTerminal(t)
	rec := osc7577.Record{Argv: []string{"old"}}
	if err := term.Adopt(rec, 201); err != nil {
		t.Fatal(err)
	}
	rec.Argv[0] = "changed"
	out := term.Records()[0]
	out.Ancestors[0].PID = 1
	if got := term.Records()[0]; got.Argv[0] != "old" || got.Ancestors[0].PID != 200 {
		t.Errorf("a caller changed the record: %+v", got)
	}
}

// The wrapper from the specification, except that it writes to $OUT instead of
// /dev/tty. It shows that a sender this package did not write is understood.
const resumeWrap = `
if [ -n "$OSC7577_TOKEN" ]; then
  args=$(for a in resume-wrap "$@"; do printf '%s' "$a" | base64 | tr -d '\n'; echo; done | paste -sd, -)
  body=$(printf 'pid=%s:time=%s:argv=%s' "$$" "$(date +%s)" "$args")
  mac=$(printf '%s:%s' "$body" "$OSC7577_TOKEN" | { sha256sum 2>/dev/null || shasum -a 256; } | cut -c1-64)
  printf '\033]7577;%s:mac=%s\033\\' "$body" "$mac" > "$OUT"
fi
unset OSC7577_TOKEN
exec "$@"
`

func TestWrapperScriptFromTheSpecification(t *testing.T) {
	skipOnWindows(t)
	out := filepath.Join(t.TempDir(), "tty")
	args := []string{"sh", "-c", "sleep 60", "", "two  words", "$(reboot)"}
	cmd := exec.Command("/bin/sh", append([]string{"-c", resumeWrap, "resume-wrap"}, args...)...)
	tok := osc7577.NewToken()
	cmd.Env = append(tok.Environ(os.Environ()), "OUT="+out)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()

	var seq []byte
	for deadline := time.Now().Add(10 * time.Second); !bytes.HasSuffix(seq, []byte(st)); {
		if time.Now().After(deadline) {
			t.Fatalf("the wrapper wrote %q", seq)
		}
		time.Sleep(10 * time.Millisecond)
		seq, _ = os.ReadFile(out)
	}
	store := &osc7577.Store{Parser: osc7577.Parser{Token: tok}, AllowElevated: true}
	if err := store.Apply(params(t, seq)); err != nil {
		t.Fatal(err)
	}
	rs := store.Records()
	if len(rs) != 1 || rs[0].Owner.PID != cmd.Process.Pid || !slices.Equal(rs[0].Argv, append([]string{"resume-wrap"}, args...)) {
		t.Errorf("records = %+v", rs)
	}
}

func FuzzParse(f *testing.F) {
	for _, ex := range specExamples {
		body, _, _ := strings.Cut(ex.body, ":mac=")
		f.Add(body)
	}
	f.Add("pid=1:time=1795543200:argv=YQ,,:cwd=Lw:need=argv")
	p := osc7577.Parser{Token: token(f), MaxSequence: 1 << 20, MaxArgs: 1 << 16}
	f.Fuzz(func(t *testing.T, body string) {
		r, err := p.Parse(sign(body), now)
		if err != nil {
			if !errors.Is(err, osc7577.ErrIgnored) && !errors.Is(err, osc7577.ErrRejected) {
				t.Fatalf("err = %v wraps neither", err)
			}
			if r.Command != nil {
				t.Fatalf("a command came with %v", err)
			}
			return
		}
		seq, err := osc7577.Encode(r, p.Token)
		if err != nil {
			t.Fatalf("Encode cannot express what Parse accepted: %v", err)
		}
		again, err := p.Parse(params(t, seq), now)
		if err != nil || !reflect.DeepEqual(again, r) {
			t.Fatalf("round trip\n got %+v, %v\nwant %+v", again, err, r)
		}
	})
}

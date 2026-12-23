package osc7577

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	introducer = "\x1b]7577;"
	terminator = "\x1b\\"
	macKey     = ":mac="
)

// Encode returns the full escape sequence for r, terminated with ESC \. It
// returns an error wrapping [ErrInvalid] for a report that every terminal
// would turn down. It does not limit the size: see [Reporter.Report].
func Encode(r Report, t Token) ([]byte, error) {
	if t.secret == nil {
		return nil, fmt.Errorf("%w: no token", ErrInvalid)
	}
	if r.PID < 1 || r.PID > math.MaxInt32 {
		return nil, fmt.Errorf("%w: pid %d", ErrInvalid, r.PID)
	}
	if r.Time.Unix() < 1 {
		return nil, fmt.Errorf("%w: time %v is not after the epoch", ErrInvalid, r.Time)
	}
	for _, k := range r.Need {
		if !isKey(k) {
			return nil, fmt.Errorf("%w: need %q", ErrInvalid, k)
		}
	}

	body := "pid=" + strconv.Itoa(r.PID) + ":time=" + strconv.FormatInt(r.Time.Unix(), 10)
	if c := r.Command; c == nil {
		body += ":clear=1"
	} else {
		if err := c.Validate(); err != nil {
			return nil, err
		}
		args := make([]string, len(c.Argv))
		for i, a := range c.Argv {
			args[i] = base64.StdEncoding.EncodeToString([]byte(a))
		}
		body += ":argv=" + strings.Join(args, ",")
		if c.Dir != "" {
			body += ":cwd=" + base64.StdEncoding.EncodeToString([]byte(c.Dir))
		}
	}
	if len(r.Need) > 0 {
		body += ":need=" + strings.Join(r.Need, ",")
	}
	return []byte(introducer + body + macKey + mac(body, t) + terminator), nil
}

func mac(body string, t Token) string {
	sum := sha256.Sum256([]byte(body + ":" + *t.secret))
	return hex.EncodeToString(sum[:])
}

// Validate returns an error wrapping [ErrInvalid] when no report can carry c.
func (c Command) Validate() error {
	err := checkArgv(c.Argv)
	if err == nil && c.Dir != "" {
		err = checkDir(c.Dir)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return nil
}

func checkArgv(argv []string) error {
	if len(argv) == 0 {
		return errors.New("argv is empty")
	}
	for _, a := range argv {
		if err := checkText("argv", a); err != nil {
			return err
		}
	}
	if !isBareName(argv[0]) && !isAbs(argv[0]) {
		return fmt.Errorf("program %q is neither a command name nor an absolute path", argv[0])
	}
	return nil
}

func checkDir(dir string) error {
	if err := checkText("cwd", dir); err != nil {
		return err
	}
	if !isAbs(dir) {
		return fmt.Errorf("cwd %q is not an absolute path", dir)
	}
	return nil
}

func checkText(key, s string) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s is not valid UTF-8", key)
	}
	for _, r := range s {
		if isControl(r) {
			return fmt.Errorf("%s contains control character %U", key, r)
		}
	}
	return nil
}

func isAbs(p string) bool {
	if runtime.GOOS == "windows" {
		return isAbsWindows(p)
	}
	return strings.HasPrefix(p, "/")
}

// isBareName reports whether s is looked up on PATH. A leading "-" would reach
// the shell or a tool such as env as an option.
func isBareName(s string) bool {
	if s == "" || s[0] == '-' {
		return false
	}
	if runtime.GOOS == "windows" {
		return isBareNameWindows(s)
	}
	return !strings.Contains(s, "/")
}

// isAbsWindows is not filepath.IsAbs, so that the rules of the specification
// can be read here and tested on every system.
func isAbsWindows(p string) bool {
	if hasDrive(p) {
		return len(p) > 2 && isSlash(p[2])
	}
	if len(p) < 2 || !isSlash(p[0]) || !isSlash(p[1]) {
		return false
	}
	server, share, _ := strings.Cut(strings.ReplaceAll(p[2:], "/", `\`), `\`)
	return server != "" && share != "" && share[0] != '\\'
}

func isBareNameWindows(s string) bool {
	return !strings.ContainsAny(s, `/\`) && !hasDrive(s)
}

func hasDrive(p string) bool {
	return len(p) > 1 && p[1] == ':' && ('a' <= p[0] && p[0] <= 'z' || 'A' <= p[0] && p[0] <= 'Z')
}

func isSlash(c byte) bool { return c == '/' || c == '\\' }

func isKey(k string) bool {
	for i := 0; i < len(k); i++ {
		if k[i] < 'a' || k[i] > 'z' {
			return false
		}
	}
	return k != ""
}

func isAlnum(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

func isControl(r rune) bool {
	return r < 0x20 || r == 0x7f || 0x80 <= r && r <= 0x9f
}

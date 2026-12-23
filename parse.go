package osc7577

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// DefaultWindow is how far the time of a report may be from the terminal's
// clock.
const DefaultWindow = 60 * time.Second

// Parser verifies and reads single reports. [Store] adds the rules that
// depend on earlier reports and on processes.
type Parser struct {
	Token Token
	// Window replaces DefaultWindow when it is not 0.
	Window time.Duration
	// MaxSequence and MaxArgs are the limits of this terminal. Values below
	// [MinSequence] and [MinArgs], such as 0, are raised to them.
	MaxSequence int
	MaxArgs     int
}

// Parse reads params, the bytes after "7577;" and before ST, received at now.
//
// A report without a correct mac at its end, or without a time inside the
// window, returns an error wrapping [ErrIgnored]. Any other fault returns an
// error wrapping [ErrRejected], along with a Report whose Time is set and
// whose PID is the owner, or 0 when the report has no usable pid.
func (p Parser) Parse(params []byte, now time.Time) (Report, error) {
	body, ok := p.verify(string(params))
	if !ok {
		return Report{}, fmt.Errorf("%w: no correct mac at the end", ErrIgnored)
	}
	pairs := strings.Split(body, ":")
	t, ok := p.reportTime(pairs, now)
	if !ok {
		return Report{}, fmt.Errorf("%w: no time within %v of the clock", ErrIgnored, p.window())
	}
	r := Report{PID: ownerPID(pairs), Time: t}

	// The terminator is one byte when it is BEL.
	size, limit := len(introducer)+len(params)+1, max(p.MaxSequence, MinSequence)
	if size > limit {
		return r, fmt.Errorf("%w: sequence is %d bytes, limit %d", ErrRejected, size, limit)
	}
	c, need, err := p.command(pairs)
	if err != nil {
		return r, fmt.Errorf("%w: %w", ErrRejected, err)
	}
	if r.PID == 0 {
		return r, fmt.Errorf("%w: no usable pid", ErrRejected)
	}
	r.Command, r.Need = c, need
	return r, nil
}

func (p Parser) verify(params string) (string, bool) {
	i := len(params) - len(macKey) - 2*sha256.Size
	if p.Token.secret == nil || i < 0 {
		return "", false
	}
	body := params[:i]
	want := macKey + mac(body, p.Token)
	return body, subtle.ConstantTimeCompare([]byte(params[i:]), []byte(want)) == 1
}

// reportTime returns the time of the report, and false unless each time in it
// is inside the window. Of several it returns the earliest, so that the report
// counts as late if any of them is.
func (p Parser) reportTime(pairs []string, now time.Time) (time.Time, bool) {
	var earliest time.Time
	for _, pair := range pairs {
		v, ok := strings.CutPrefix(pair, "time=")
		if !ok {
			continue
		}
		sec, err := strconv.ParseInt(v, 10, 64)
		if err != nil || !isNumber(v) {
			return time.Time{}, false
		}
		// Sub returns the longest Duration instead of overflowing.
		t := time.Unix(sec, 0)
		if d := now.Sub(t); d > p.window() || d < -p.window() {
			return time.Time{}, false
		}
		if earliest.IsZero() || t.Before(earliest) {
			earliest = t
		}
	}
	return earliest, !earliest.IsZero()
}

func (p Parser) window() time.Duration {
	if p.Window == 0 {
		return DefaultWindow
	}
	return p.Window
}

func ownerPID(pairs []string) int {
	pid := 0
	found := false
	for _, pair := range pairs {
		v, ok := strings.CutPrefix(pair, "pid=")
		if !ok || !isNumber(v) {
			continue
		}
		if found {
			return 0
		}
		found = true
		if n, err := strconv.ParseInt(v, 10, 32); err == nil {
			pid = int(n)
		}
	}
	return pid
}

func (p Parser) command(pairs []string) (*Command, []string, error) {
	// Parse has cut off the mac at the end, so another one repeats it.
	values := map[string]string{"mac": ""}
	for _, pair := range pairs {
		k, v, ok := strings.Cut(pair, "=")
		if !ok || !isKey(k) || !isValue(v) {
			return nil, nil, fmt.Errorf("malformed pair %q", k)
		}
		if _, ok := values[k]; ok {
			return nil, nil, fmt.Errorf("repeated key %s", k)
		}
		values[k] = v
	}

	var need []string
	if v, ok := values["need"]; ok {
		need = strings.Split(v, ",")
		for _, k := range need {
			if !slices.Contains(knownKeys, k) {
				return nil, nil, fmt.Errorf("need %q", k)
			}
		}
	}
	var c Command
	if v, ok := values["cwd"]; ok {
		dir, err := decode("cwd", v)
		if err != nil {
			return nil, nil, err
		}
		if err := checkDir(dir); err != nil {
			return nil, nil, err
		}
		c.Dir = dir
	}

	argv, hasArgv := values["argv"]
	flag, hasClear := values["clear"]
	if hasArgv == hasClear {
		return nil, nil, errors.New("want exactly one of argv and clear")
	}
	if hasClear {
		if flag != "1" {
			return nil, nil, fmt.Errorf("clear %q", flag)
		}
		return nil, need, nil
	}
	c.Argv = strings.Split(argv, ",")
	if limit := max(p.MaxArgs, MinArgs); len(c.Argv) > limit {
		return nil, nil, fmt.Errorf("argv has %d elements, limit %d", len(c.Argv), limit)
	}
	for i, v := range c.Argv {
		a, err := decode("argv", v)
		if err != nil {
			return nil, nil, err
		}
		c.Argv[i] = a
	}
	if err := checkArgv(c.Argv); err != nil {
		return nil, nil, err
	}
	return &c, need, nil
}

var knownKeys = []string{"pid", "time", "mac", "argv", "cwd", "clear", "need"}

// decode reads base64 whose padding is either complete or left out.
func decode(key, v string) (string, error) {
	enc := base64.RawStdEncoding
	if strings.Contains(v, "=") {
		enc = base64.StdEncoding
	}
	b, err := enc.DecodeString(v)
	if err != nil {
		return "", fmt.Errorf("%s is not base64: %w", key, err)
	}
	return string(b), nil
}

// isNumber reports whether v matches [1-9][0-9]*.
func isNumber(v string) bool {
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return false
		}
	}
	return v != "" && v[0] != '0'
}

func isValue(v string) bool {
	for i := 0; i < len(v); i++ {
		if !isAlnum(v[i]) && strings.IndexByte("_.,+/=-", v[i]) < 0 {
			return false
		}
	}
	return true
}

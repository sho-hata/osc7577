package osc7577

import (
	"cmp"
	"errors"
	"io"
	"os"
	"time"
)

// Reporter sends the reports of one program.
type Reporter struct {
	// W is the terminal, normally /dev/tty. Each report is one Write call.
	W     io.Writer
	Token Token
	// PID is the program that the command brings back. 0 means this process.
	PID int
}

// Report tells the terminal to bring the program back with c. Call it again
// whenever c changes, and when the program gets the terminal back.
//
// The earlier command must not be resumed in place of one that the terminal
// never records. So when c cannot be expressed, Report sends clear and
// returns an error wrapping [ErrInvalid]. When c is over [MinSequence] or
// [MinArgs], Report sends clear and then c, which only a terminal with higher
// limits accepts.
func (r *Reporter) Report(c Command) error {
	now := time.Now()
	removal, err := r.encode(nil, now)
	if err != nil {
		return err
	}
	seq, err := r.encode(&c, now)
	if err != nil {
		_, werr := r.W.Write(removal)
		return errors.Join(err, werr)
	}
	if len(seq) > MinSequence || len(c.Argv) > MinArgs {
		seq = append(removal, seq...)
	}
	_, err = r.W.Write(seq)
	return err
}

// Clear removes the record. Call it when the user ends the program, not on
// SIGHUP, SIGTERM or the loss of the terminal: those arrive when the terminal
// ends, which is when the record is needed.
func (r *Reporter) Clear() error {
	b, err := r.encode(nil, time.Now())
	if err != nil {
		return err
	}
	_, err = r.W.Write(b)
	return err
}

func (r *Reporter) encode(c *Command, now time.Time) ([]byte, error) {
	return Encode(Report{PID: cmp.Or(r.PID, os.Getpid()), Time: now, Command: c}, r.Token)
}

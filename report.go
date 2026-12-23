// Package osc7577 implements the Program Resume Protocol (OSC 7577),
// revision 0.6 (2026-12-01):
// https://www.superlogical.com/rex/docs/build/program-resume
//
// Programs use [TakeToken] and [Reporter] to tell the terminal how to bring
// them back. Terminals use [NewToken], [Store] and [LoadRecords] to verify
// reports and keep the records, and the restore package to run them.
package osc7577

import (
	"errors"
	"time"
)

// ErrInvalid is wrapped by errors for a report or a record that the protocol
// cannot express, such as a relative path or a newline in an argument.
var ErrInvalid = errors.New("osc7577: invalid report")

// The two ways a terminal turns a report down. [Parser.Parse] and
// [Store.Apply] wrap one of them.
var (
	// ErrIgnored means the report has no effect at all. Its sender is
	// unknown, so no record may change because of it.
	ErrIgnored = errors.New("osc7577: report ignored")
	// ErrRejected means the report is genuine but not acceptable. The
	// records of its owner have to go.
	ErrRejected = errors.New("osc7577: report rejected")
)

// Sizes that every terminal accepts, from the "Limits" section of the
// specification. MinSequence counts the whole escape sequence.
const (
	MinSequence = 2048
	MinArgs     = 64
)

// Command brings a program back.
type Command struct {
	// Argv is the program and its arguments. The program is a bare command
	// name, looked up on PATH when it is resumed, or an absolute path.
	Argv []string
	// Dir is the absolute path of the directory to resume in. Empty leaves
	// it out of the report.
	Dir string
}

// Report is one OSC 7577 report.
type Report struct {
	// PID is the owning process, the one that Command brings back.
	PID int
	// Time is when the report was made. The protocol carries whole seconds.
	Time time.Time
	// Command replaces the record of PID. Nil removes it (the clear key).
	Command *Command
	// Need names keys the terminal has to implement to accept the report.
	Need []string
}

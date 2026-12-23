package osc7577

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"time"
)

// ExitGrace is how long a record outlives its owner. At logout a program can
// exit just before the terminal does, and its record is still wanted.
const ExitGrace = 2 * time.Second

// Owner identifies a process, even after its PID went to another one.
type Owner struct {
	PID   int    `json:"pid"`
	Start uint64 `json:"start"`
}

// Record is a command that a terminal may run when it restores.
type Record struct {
	Owner Owner    `json:"owner"`
	Argv  []string `json:"argv"`
	// Dir is the directory to start in, empty when unknown. See
	// [Record.StartDir].
	Dir string `json:"dir,omitempty"`
	// DirReported means the program sent Dir itself.
	DirReported bool `json:"dir_reported,omitempty"`
	// First means the owner was the first process on the pseudo-terminal,
	// with no shell above it.
	First bool `json:"first,omitempty"`
	// User is who the terminal ran as, in the form of os/user.User.Uid.
	User string `json:"user"`
	// Ancestors are the processes above the owner, nearest first.
	Ancestors  []Owner   `json:"ancestors,omitempty"`
	ReportedAt time.Time `json:"reported_at"`
	// ExitedAt is when the owner was found to have exited, zero while it
	// runs.
	ExitedAt time.Time `json:"exited_at,omitzero"`
}

// Store keeps the records of one terminal. Set the fields before the first
// call and do not change them. A Store is not safe for concurrent use.
type Store struct {
	Parser
	// Leader is the first process on the pseudo-terminal. Reports for a
	// process with another controlling terminal are rejected. 0 skips that
	// and leaves [Record.First] unset.
	Leader int
	// AllowElevated accepts reports although the terminal runs as root or
	// with elevated rights. Set it only when the user asked for that.
	AllowElevated bool
	// Allow can reject a report that passed every other check, for example
	// because its command is not on a list of trusted ones.
	Allow func(Report) error
	// TrackedDir returns the directory learned from OSC 7. Any displayed
	// text can set it, so set this only when the user opted in.
	TrackedDir func() string
	// OnChange is called with [Store.Records] after each change to them, so
	// that a terminal which saves them does not lose one in a crash.
	OnChange func([]Record)
	// Lookup replaces [LookupProcess]. It returns [os.ErrProcessDone] for a
	// process that does not run. If it returns [errors.ErrUnsupported], the
	// Store checks no processes and keeps only the last record.
	Lookup func(pid int) (Process, error)
	// Now replaces [time.Now].
	Now func() time.Time

	records []Record
	// heard has each PID with a report that was not ignored, and the time of
	// the last accepted one. It forgets none: when the clock is set back, the
	// window alone lets an old report in again.
	heard     map[int]time.Time
	discarded bool
}

var errDiscarded = errors.New("osc7577: the user closed the terminal")

// elevated is a variable so that tests can replace it.
var elevated = isElevated

// Elevated reports whether this process runs as root or with elevated rights.
// Such a terminal should not resume programs either, unless the user asked for
// that.
func Elevated() bool { return elevated() }

// Apply handles one report. params are the bytes after "7577;" and before ST.
// It returns nil when the report was accepted, and otherwise an error wrapping
// [ErrIgnored] or [ErrRejected]. No reply goes to the program in either case.
func (s *Store) Apply(params []byte) error {
	now := s.now()
	r, err := s.Parse(params, now)
	if errors.Is(err, ErrIgnored) {
		return err
	}
	if r.Time.Before(s.heard[r.PID]) {
		return fmt.Errorf("%w: pid %d already sent a later one", ErrIgnored, r.PID)
	}
	if err == nil && s.discarded {
		err = fmt.Errorf("%w: %w", ErrRejected, errDiscarded)
	}
	var rec Record
	var known bool
	if err == nil && r.Command != nil {
		if rec, known, err = s.record(r, now); err != nil {
			err = fmt.Errorf("%w: %w", ErrRejected, err)
		}
	}

	accepted := s.heard[r.PID]
	if err == nil {
		accepted = r.Time
	}
	if s.heard == nil {
		s.heard = map[int]time.Time{}
	}
	s.heard[r.PID] = accepted
	if err != nil || r.Command == nil {
		s.remove(r.PID)
		return err
	}
	s.put(rec, known)
	return nil
}

// Refresh looks for owners that exited and drops their records after
// [ExitGrace]. Call it about once a second, because an exit counts from the
// call that finds it, and once more right before the terminal ends. An owner
// that cannot be looked up for another reason keeps its record.
func (s *Store) Refresh() {
	now := s.now()
	changed := false
	kept := make([]Record, 0, len(s.records))
	for _, rec := range s.records {
		p, known, err := s.lookup(rec.Owner.PID)
		if !known {
			return
		}
		gone := errors.Is(err, os.ErrProcessDone) || err == nil && p.Start != rec.Owner.Start
		if gone && rec.ExitedAt.IsZero() {
			rec.ExitedAt = now
			changed = true
		}
		if !rec.ExitedAt.IsZero() && now.Sub(rec.ExitedAt) > ExitGrace {
			changed = true
			continue
		}
		kept = append(kept, rec)
	}
	if changed {
		s.records = kept
		s.changed()
	}
}

// Adopt gives rec to the process that a restore started, until that process
// reports or exits. If it already reported, Adopt changes nothing.
//
// Call it once the resume counts as successful, such as when the process has
// run for a few seconds. Before that the record is in no Store, so a resume
// that crashes the terminal is not run again.
func (s *Store) Adopt(rec Record, pid int) error {
	if pid < 1 {
		return fmt.Errorf("osc7577: no process with pid %d", pid)
	}
	if s.discarded {
		return errDiscarded
	}
	if _, ok := s.heard[pid]; ok {
		return nil
	}
	p, known, err := s.lookup(pid)
	if err != nil {
		return err
	}
	rec = rec.clone()
	rec.ExitedAt = time.Time{}
	s.own(&rec, pid, p)
	s.put(rec, known)
	return nil
}

// Discard removes every record and takes no more: a program can still report
// when it gets SIGHUP. Call it when the user closes the terminal on purpose. Do
// not call it for RIS, DECSTR or any other escape sequence.
func (s *Store) Discard() {
	s.discarded = true
	if len(s.records) > 0 {
		s.records = nil
		s.changed()
	}
}

// Records returns every record, the last reported first.
func (s *Store) Records() []Record {
	out := make([]Record, len(s.records))
	for i, r := range s.records {
		out[i] = r.clone()
	}
	return out
}

func (r Record) clone() Record {
	r.Argv = slices.Clone(r.Argv)
	r.Ancestors = slices.Clone(r.Ancestors)
	return r
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// lookup returns known as false, and no error, when processes cannot be
// checked.
func (s *Store) lookup(pid int) (p Process, known bool, err error) {
	find := s.Lookup
	if find == nil {
		find = LookupProcess
	}
	p, err = find(pid)
	if errors.Is(err, errors.ErrUnsupported) {
		return Process{}, false, nil
	}
	return p, true, err
}

// record applies the rules that depend on this terminal and on the owner, and
// builds the record of r. known is false when processes cannot be checked.
func (s *Store) record(r Report, now time.Time) (rec Record, known bool, err error) {
	if !s.AllowElevated && Elevated() {
		return rec, false, errors.New("the terminal runs with elevated rights")
	}
	owner, known, err := s.lookup(r.PID)
	i := slices.IndexFunc(s.records, func(old Record) bool { return old.Owner.PID == r.PID })
	exited := i >= 0 && errors.Is(err, os.ErrProcessDone)
	switch {
	case exited:
		// At shutdown a program can report and exit before its report is
		// read. What the terminal knew about it still holds.
		rec = s.records[i].clone()
		if rec.ExitedAt.IsZero() {
			rec.ExitedAt = now
		}
	case err != nil:
		return rec, known, err
	default:
		if known {
			if err := s.checkOwner(owner); err != nil {
				return rec, known, err
			}
		}
		s.own(&rec, r.PID, owner)
	}

	rec.Argv, rec.ReportedAt = slices.Clone(r.Command.Argv), now
	rec.User, _ = currentUser()
	if r.Command.Dir != "" {
		rec.Dir, rec.DirReported = r.Command.Dir, true
	} else if !exited || rec.DirReported {
		rec.Dir, rec.DirReported = s.fallbackDir(owner), false
	}
	// Last, because Allow gets r and could change it.
	if s.Allow != nil {
		if err := s.Allow(r); err != nil {
			return rec, known, err
		}
	}
	return rec, known, nil
}

func (s *Store) checkOwner(owner Process) error {
	if me, err := currentUser(); err != nil || owner.User != me {
		return fmt.Errorf("pid %d runs as another user", owner.PID)
	}
	if s.Leader == 0 {
		return nil
	}
	leader, known, err := s.lookup(s.Leader)
	if known && err == nil && leader.TTY != owner.TTY {
		return fmt.Errorf("pid %d has another controlling terminal", owner.PID)
	}
	return nil
}

// fallbackDir finds a directory for a report without cwd. It skips one that a
// report could not carry, because LoadRecords refuses a file with such a
// record.
func (s *Store) fallbackDir(owner Process) string {
	if checkDir(owner.Dir) == nil {
		return owner.Dir
	}
	if s.TrackedDir != nil {
		if dir := s.TrackedDir(); checkDir(dir) == nil {
			return dir
		}
	}
	return ""
}

func (s *Store) own(rec *Record, pid int, p Process) {
	rec.Owner = Owner{PID: pid, Start: p.Start}
	rec.First = pid == s.Leader
	rec.Ancestors = nil
	seen := map[int]bool{pid: true}
	for above := p.Parent; above > 0 && !seen[above]; {
		p, known, err := s.lookup(above)
		if !known || err != nil {
			return
		}
		rec.Ancestors = append(rec.Ancestors, Owner{PID: above, Start: p.Start})
		seen[above] = true
		above = p.Parent
	}
}

// put stores rec in place of the record of the same PID. When processes are
// not known it replaces every record, because nothing would remove one whose
// program is gone.
func (s *Store) put(rec Record, known bool) {
	s.records = slices.DeleteFunc(s.records, func(r Record) bool {
		return !known || r.Owner.PID == rec.Owner.PID
	})
	s.records = slices.Insert(s.records, 0, rec)
	// An adopted record can be older than the ones already here.
	slices.SortStableFunc(s.records, func(a, b Record) int { return b.ReportedAt.Compare(a.ReportedAt) })
	s.changed()
}

func (s *Store) remove(pid int) {
	n := len(s.records)
	s.records = slices.DeleteFunc(s.records, func(r Record) bool { return r.Owner.PID == pid })
	if len(s.records) != n {
		s.changed()
	}
}

func (s *Store) changed() {
	if s.OnChange != nil {
		s.OnChange(s.Records())
	}
}

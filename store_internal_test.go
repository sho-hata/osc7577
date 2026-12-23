package osc7577

import (
	"errors"
	"os"
	"testing"
	"time"
)

func TestElevatedTerminalNeedsOptIn(t *testing.T) {
	was := elevated
	t.Cleanup(func() { elevated = was })
	elevated = func() bool { return true }

	now := time.Now()
	token := NewToken()
	apply := func(s *Store, c *Command) error {
		t.Helper()
		seq, err := Encode(Report{PID: 100, Time: now, Command: c}, token)
		if err != nil {
			t.Fatal(err)
		}
		return s.Apply(params(seq))
	}
	newStore := func(allow bool) *Store {
		return &Store{
			Parser:        Parser{Token: token},
			AllowElevated: allow,
			Lookup:        func(int) (Process, error) { return Process{}, errors.ErrUnsupported },
		}
	}

	s := newStore(true)
	if err := apply(s, &Command{Argv: []string{"nvim"}}); err != nil || len(s.Records()) != 1 {
		t.Fatalf("with opt-in: err = %v, records = %+v", err, s.Records())
	}

	s = newStore(false)
	if err := s.Adopt(Record{Argv: []string{"nvim"}}, 100); err != nil {
		t.Fatal(err)
	}
	if err := apply(s, &Command{Argv: []string{"nvim"}}); !errors.Is(err, ErrRejected) || len(s.Records()) != 0 {
		t.Errorf("without opt-in: err = %v, records = %+v; want ErrRejected and none", err, s.Records())
	}
	if err := apply(s, nil); err != nil {
		t.Errorf("clear without opt-in: %v", err)
	}
}

func TestElevated(t *testing.T) {
	// CI runs this as a normal user, and a container as root.
	if got, want := Elevated(), os.Geteuid() == 0; os.Geteuid() >= 0 && got != want {
		t.Errorf("Elevated() = %v for uid %d", got, os.Geteuid())
	}
}

func params(seq []byte) []byte {
	return seq[len(introducer) : len(seq)-len(terminator)]
}

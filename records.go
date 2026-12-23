package osc7577

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// ErrDirGone is returned by [Record.StartDir].
var ErrDirGone = errors.New("osc7577: the reported directory no longer exists")

// ErrInsecure is returned by [SaveRecords] and [LoadRecords] for a file that
// another user can read, change or replace.
var ErrInsecure = errors.New("osc7577: other users can access the record file")

// Roots drops each record whose owner ran below the owner of another record,
// because the ancestor is expected to bring it back. A terminal resumes at
// most one of the rest in the foreground of a pseudo-terminal.
func Roots(records []Record) []Record {
	owners := make(map[Owner]bool, len(records))
	for _, r := range records {
		owners[r.Owner] = true
	}
	return slices.DeleteFunc(slices.Clone(records), func(r Record) bool {
		return slices.ContainsFunc(r.Ancestors, func(o Owner) bool { return owners[o] })
	})
}

// StartDir returns the directory to resume in. fallback is where the terminal
// would start a new shell. It returns [ErrDirGone] when the program reported a
// directory that no longer exists: the record should not be resumed then.
func (r Record) StartDir(fallback string) (string, error) {
	if fi, err := os.Stat(r.Dir); err == nil && fi.IsDir() {
		return r.Dir, nil
	}
	if r.DirReported {
		return "", ErrDirGone
	}
	return fallback, nil
}

// SaveRecords replaces the file at path in one step. Use one file for each
// terminal. Only the current user can read or change the file.
//
// It returns an error wrapping [ErrInsecure] when another user can replace
// files in the directory. It judges that by the mode and the owner of the
// directory, not by an access control list, and does not check the directories
// above that one.
// Outside Unix it checks nothing. On Windows the file inherits the access
// control list of the directory, so use one inside the user's profile.
func SaveRecords(path string, records []Record) error {
	if err := checkPrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	b, err := json.Marshal(records)
	if err != nil {
		return err
	}
	// CreateTemp makes the file with mode 0600.
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	err = removeACL(f)
	if err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// LoadRecords reads a file that [SaveRecords] wrote. It leaves out records of
// another user, which must not be resumed. A missing file has no records.
//
// It returns an error wrapping [ErrInsecure] unless the file is a regular one
// that belongs to the current user and gives no permission to anyone else, in a
// directory that [SaveRecords] accepts. Outside Unix it does not check that. A
// file with a record that no report could have made returns an error wrapping
// [ErrInvalid].
func LoadRecords(path string) ([]Record, error) {
	f, err := openPrivate(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	var records []Record
	if err := json.Unmarshal(b, &records); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrInvalid, path, err)
	}
	for _, r := range records {
		if err := (Command{Argv: r.Argv, Dir: r.Dir}).Validate(); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	me, err := currentUser()
	return slices.DeleteFunc(records, func(r Record) bool { return err != nil || r.User != me }), nil
}

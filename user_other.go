//go:build !unix && !windows

package osc7577

import (
	"errors"
	"os"
)

func currentUser() (string, error) { return "", errors.ErrUnsupported }

func isElevated() bool { return false }

func openPrivate(path string) (*os.File, error) { return os.Open(path) }

func checkPrivateDir(string) error { return nil }

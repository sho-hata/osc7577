//go:build !darwin && !linux

package osc7577

import (
	"errors"
	"fmt"
)

func lookupProcess(int) (Process, error) {
	return Process{}, fmt.Errorf("osc7577: looking up a process: %w", errors.ErrUnsupported)
}

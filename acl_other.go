//go:build !darwin

package osc7577

import "os"

// removeACL has nothing to do on Linux, where mode 0600 also limits an
// inherited access control list. For Windows, see [SaveRecords].
func removeACL(*os.File) error { return nil }

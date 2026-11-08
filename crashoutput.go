package main

import (
	"fmt"
	"os"
	"runtime/debug"
)

// setCrashOutput makes the Go runtime also write fatal errors and
// unrecovered panics (including the goroutine dump) to path. The file
// is opened for appending so output from an earlier crash is never
// truncated; rotating old crash files is left to the service scripts.
func setCrashOutput(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("opening crash log: %w", err)
	}
	// SetCrashOutput duplicates the file descriptor, so f can be closed.
	defer f.Close()

	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		return fmt.Errorf("setting crash output: %w", err)
	}
	return nil
}

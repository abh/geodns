package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const crashHelperEnv = "GEODNS_TEST_CRASH_OUTPUT"

// TestCrashOutputHelper is run as a child process by TestCrashOutput.
func TestCrashOutputHelper(t *testing.T) {
	path := os.Getenv(crashHelperEnv)
	if path == "" {
		t.Skip("helper for TestCrashOutput")
	}
	if err := setCrashOutput(path); err != nil {
		t.Fatal(err)
	}
	panic("geodns crash output test")
}

func TestCrashOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "crash.log")

	// existing content must be kept, not truncated
	if err := os.WriteFile(path, []byte("earlier crash\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashOutputHelper$")
	cmd.Env = append(os.Environ(), crashHelperEnv+"="+path)
	if err := cmd.Run(); err == nil {
		t.Fatal("helper process was expected to crash")
	}

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	if !strings.HasPrefix(out, "earlier crash\n") {
		t.Errorf("crash log was truncated: %q", out)
	}
	if !strings.Contains(out, "panic: geodns crash output test") {
		t.Errorf("crash log is missing the panic message: %q", out)
	}
	if !strings.Contains(out, "goroutine ") {
		t.Errorf("crash log is missing the goroutine dump: %q", out)
	}
}

func TestCrashOutputOpenError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing-dir", "crash.log")
	if err := setCrashOutput(path); err == nil {
		t.Fatal("expected an error for a missing directory")
	}
}

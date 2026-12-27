package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The test cases that every implementation of shall shares only use the command
// line and the files of a repository. Run with SHALL_TESTS set to the directory
// that holds them and run.py.
func TestSharedCases(t *testing.T) {
	t.Parallel()
	dir := os.Getenv("SHALL_TESTS")
	if dir == "" {
		t.Skip("SHALL_TESTS is not set")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is missing")
	}
	program := filepath.Join(t.TempDir(), "shall")
	if out, err := exec.Command("go", "build", "-o", program, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	cmd := exec.Command(python, "run.py", program)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run.py: %v\n%s", err, out)
	}
}

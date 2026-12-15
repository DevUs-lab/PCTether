package main

import (
	"fmt"
	"os/exec"
)

// run executes a system command and returns a formatted error on failure.
// Shared by all platform-specific adapter implementations.
func run(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %v: %s", name, args, out)
	}
	return nil
}

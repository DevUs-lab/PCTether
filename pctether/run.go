package main

import (
	"context"
	"fmt"
	"os/exec"
	"time"
)

const systemCmdTimeout = 5 * time.Second

// run executes a system command and returns a formatted error on failure.
// Shared by all platform-specific adapter implementations.
func run(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), systemCmdTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %v: %s (%w)", name, args, out, err)
	}
	return nil
}

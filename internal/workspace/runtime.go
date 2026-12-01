package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Runner runs the container CLI. Docker and Podman share the subset of flags al uses.
type Runner interface {
	// Name is "docker" or "podman".
	Name() string
	// Output runs the CLI and returns trimmed stdout; the error includes stderr.
	Output(ctx context.Context, args ...string) (string, error)
	// Run runs the CLI attached to the terminal, with extra environment variables.
	Run(ctx context.Context, env []string, args ...string) error
}

// CLI is the Runner backed by the docker or podman binary.
type CLI struct {
	name, path string
}

// DetectCLI returns the forced runtime if set, otherwise docker if installed, otherwise podman.
func DetectCLI(forced string) (*CLI, error) {
	candidates := []string{"docker", "podman"}
	if forced != "" {
		candidates = []string{forced}
	}
	for _, name := range candidates {
		if path, err := exec.LookPath(name); err == nil {
			return &CLI{name: name, path: path}, nil
		}
	}
	return nil, fmt.Errorf("no container runtime found (tried %s)", strings.Join(candidates, ", "))
}

// Name implements Runner.
func (c *CLI) Name() string { return c.name }

// Output implements Runner.
func (c *CLI) Output(ctx context.Context, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, c.path, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return strings.TrimSpace(stdout.String()), fmt.Errorf("%s %s: %w: %s", c.name, args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// Run implements Runner.
func (c *CLI) Run(ctx context.Context, env []string, args ...string) error {
	cmd := exec.CommandContext(ctx, c.path, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), env...)
	err := cmd.Run()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return &ExitError{Code: exitErr.ExitCode()}
	}
	return err
}

// ExitError carries the exit code of a command whose output already went to the terminal.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }
